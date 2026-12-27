package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 6, 11, 17, 0, 0, 0, time.Local)

// readTasks builds tasks from JSON as the API sends it: 1 to 21 June, linear, in euros, unless said otherwise.
func readTasks(t *testing.T, rows ...string) []Task {
	t.Helper()
	var tasks []Task
	for _, row := range rows {
		task := Task{Type: "task", CostDistribution: "linear", Currency: "EUR", StartPlanned: "2026-06-01T12:00:00Z", FinishPlanned: "2026-06-21T12:00:00Z"}
		if err := json.Unmarshal([]byte(row), &task); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	return withEffectiveDates(tasks, false)
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestEvm_FollowsTheRulesOfTheWebApp(t *testing.T) {
	m := getEvmMetrics(readTasks(t,
		`{"id":"done","cost_planned":1000,"cost_actual":800,"progress":100,"finish_date_planned":"2026-06-05T12:00:00Z"}`,
		`{"id":"half","cost_planned":2000,"cost_actual":1500,"progress":50}`), testNow)
	if m.BAC != 3000 || m.PV != 2000 || m.EV != 2000 || m.AC != 2300 || !near(*m.CPI, 2000.0/2300) || *m.SPI != 1 || !near(m.EAC, 3450) || !near(m.VAC, -450) {
		t.Errorf("%+v", m)
	}

	m = getEvmMetrics(readTasks(t,
		`{"id":"board","type":"kanban","cost_planned":1000}`,
		`{"id":"parent","parent_id":"board","cost_planned":1000}`,
		`{"id":"a","parent_id":"parent","cost_planned":500}`,
		`{"id":"b","parent_id":"parent","cost_planned":500}`,
		`{"id":"masked","cost_planned":300,"access_level":"metadata"}`), testNow)
	if m.BAC != 1000 || m.TaskCount != 2 {
		t.Errorf("sums counted twice, or a masked task: %+v", m)
	}

	m = getEvmMetrics(readTasks(t, `{"id":"a","cost_planned":1000,"cost_actual":900}`), testNow)
	if *m.CPI != 0 || m.EAC != 1900 {
		t.Errorf("money without a result: %+v", m)
	}
	if m = getEvmMetrics(readTasks(t, `{"id":"a"}`), testNow); m.CPI != nil || m.SPI != nil || m.EAC != 0 {
		t.Errorf("no basis for an index: %+v", m)
	}
	m = getEvmMetrics(readTasks(t,
		`{"id":"parts","cost_planned":100,"item_cost_actual":20,"man_cost_actual":5,"progress":50}`,
		`{"id":"linear","cost_planned":100,"progress":50}`,
		`{"id":"start","cost_planned":100,"progress":1,"cost_distribution":"on_start"}`,
		`{"id":"finish","cost_planned":100,"progress":99,"cost_distribution":"on_finish"}`,
		`{"id":"undated","cost_planned":100,"start_date_planned":"","finish_date_planned":""}`), testNow)
	if m.AC != 25+50+100+0 || m.EstimatedCount != 3 || m.UndatedCount != 1 || !m.HasRecordedCosts {
		t.Errorf("estimated costs: %+v", m)
	}
}

func TestSCurve_FollowsTheHistoryAndEndsWithTodaysFigures(t *testing.T) {
	tasks := readTasks(t, `{"id":"a","cost_planned":1000,"cost_actual":600,"progress":40,"finish_date_planned":"2026-06-13T12:00:00Z"}`)
	event := func(field string, old, value float64, day int) progressEvent {
		return progressEvent{"a", field, &old, value, time.Date(2026, 6, day, 12, 0, 0, 0, time.Local)}
	}
	points := getSCurve(tasks, []progressEvent{event("progress", 25, 40, 8), event("progress", 10, 25, 5), event("cost_actual", 0, 600, 9)}, testNow)
	at := map[string]curvePoint{}
	for _, point := range points {
		at[formatDay(point.day)] = point
	}
	if at["2026-06-04"].EV != 100 || at["2026-06-05"].EV != 250 || at["2026-06-08"].EV != 400 || at["2026-06-08"].AC != 0 || at["2026-06-09"].AC != 600 {
		t.Errorf("history: %+v", at)
	}
	m := getEvmMetrics(tasks, testNow)
	if today := at["2026-06-11"]; today.PV != m.PV || today.EV != m.EV || today.AC != m.AC || at["2026-06-12"].isKnown {
		t.Errorf("today: %+v, metrics %+v", today, m)
	}
	if last := points[len(points)-1]; last.PV != 1000 || formatDay(last.day) != "2026-06-13" {
		t.Errorf("end: %+v", last)
	}
	if getSCurve(readTasks(t, `{"id":"a","start_date_planned":"","finish_date_planned":""}`), nil, testNow) != nil {
		t.Error("a curve without dates")
	}
	if lines := drawCurve(points, "EUR"); len(lines) != chartHeight+2 {
		t.Errorf("%d lines", len(lines))
	}
}

func TestCriticalPath(t *testing.T) {
	slack := map[string]int{}
	for _, node := range getCriticalPath(readTasks(t,
		`{"id":"a","duration_days":5}`,
		`{"id":"b","duration_days":3,"offset_days":2,"predecessors":["a"]}`,
		`{"id":"c","duration_days":1,"predecessors":"[\"a\",\"gone\"]"}`,
		`{"id":"end","type":"milestone","duration_days":0,"predecessors":["b","c"]}`,
		`{"id":"x","duration_days":1,"predecessors":["y"]}`,
		`{"id":"y","duration_days":1,"predecessors":["x"]}`)) {
		slack[node.task.ID] = node.slack()
	}
	if fmt.Sprint(slack) != "map[a:0 b:0 c:4 end:0]" {
		t.Errorf("slack: %v", slack)
	}
	early := getCriticalPath(readTasks(t,
		`{"id":"early","progress":100,"duration_days":9,"start_date_actual":"2026-06-01","finish_date_actual":"2026-06-03"}`,
		`{"id":"next","duration_days":2,"start_date_planned":"2026-06-03","predecessors":["early"]}`,
		`{"id":"long","duration_days":4}`))
	for _, node := range early {
		if node.slack() != 0 {
			t.Errorf("a task that was done early still counts as planned: %s %d", node.task.ID, node.slack())
		}
	}
}

func TestTaskStates(t *testing.T) {
	states := taskStates(readTasks(t,
		`{"id":"done","progress":100}`,
		`{"id":"open","progress":20}`,
		`{"id":"free","predecessors":["done"]}`,
		`{"id":"board","type":"kanban"}`,
		`{"id":"waits","parent_id":"board","predecessors":["open"],"progress":10}`))
	if fmt.Sprint(states) != "map[board:blocked done:done free:to do open:in progress waits:blocked]" {
		t.Error(states)
	}
	overdue := readTasks(t, `{"id":"a","finish_date_planned":"2026-06-10T00:00:00Z"}`, `{"id":"b","finish_date_planned":"2026-06-11T00:00:00Z"}`)
	if !isOverdue(overdue[0], dayOf(testNow)) || isOverdue(overdue[1], dayOf(testNow)) {
		t.Error("a task is overdue from the day after its last day")
	}
}

func TestEffectiveDates_AddTheWaitOfLeveledTasks(t *testing.T) {
	row := Task{StartPlanned: "2026-06-01T00:00:00Z", StartEstimated: "2026-06-03T00:00:00Z", LevelingDelay: 2}
	free, leveled := withEffectiveDates([]Task{row}, false)[0], withEffectiveDates([]Task{row}, true)[0]
	if dayText(free.Start) != "2026-06-03" || dayText(leveled.Start) != "2026-06-05" {
		t.Error(free.Start, leveled.Start)
	}
}

func TestBurndown(t *testing.T) {
	tasks := readTasks(t, `{"id":"a","duration_days":4,"progress":50}`, `{"id":"b","duration_days":2,"progress":100,"properties":{"sprint_id":"s"}}`, `{"id":"other","duration_days":9}`)
	s := sprint{ID: "s", StartDate: "2026-06-09T00:00:00Z", EndDate: "2026-06-12T00:00:00Z", TaskIDs: idList{"a"}}
	zero := 0.0
	days := getBurndown(s, tasks, []progressEvent{{"a", "progress", &zero, 50, time.Date(2026, 6, 10, 9, 0, 0, 0, time.Local)}, {"b", "progress", &zero, 100, time.Date(2026, 6, 11, 9, 0, 0, 0, time.Local)}}, testNow)
	if len(days) != 3 || days[0].remaining != 6 || days[1].remaining != 4 || days[2].remaining != 2 || days[0].ideal != 4.5 {
		t.Errorf("%+v", days)
	}
	if f := s.figures(tasks); *f.plannedDays != 6 || *f.completedDays != 4 || *f.tasksTotal != 2 || *f.tasksDone != 1 {
		t.Error("figures of the running sprint")
	}
}

func TestFindTask_TakesNoneWhenSeveralFit(t *testing.T) {
	tasks := readTasks(t, `{"id":"1a2b","title":"Order timber"}`, `{"id":"1a9c","title":"Order windows"}`, `{"id":"77","title":"Roof"}`, `{"id":"78","title":"Roof inspection"}`)
	for ref, want := range map[string]string{"@1a2b": "1a2b", "1a2": "1a2b", "@timber": "1a2b", "@roof": "77", "@inspection": "78"} {
		if got, err := findTask(ref, tasks); err != nil || got.ID != want {
			t.Errorf("%s: %s %v", ref, got.ID, err)
		}
	}
	for _, ref := range []string{"@order", "@1a", "@", "", "@nothing"} {
		if got, err := findTask(ref, tasks); err == nil {
			t.Errorf("%q took %s", ref, got.ID)
		}
	}
}

func TestListChanges_GiveTheListOfTheAPI(t *testing.T) {
	task := func(id string, progress float64) Task { return Task{ID: id, Progress: progress} }
	before := []Task{task("a", 0), task("b", 0), task("c", 0)}
	after := listChanges{Partial: true, Data: []Task{task("x", 0), task("y", 0), task("c", 5)}, Removed: []string{"b"}, Moved: [][2]string{{"c", ""}, {"x", "a"}, {"y", "x"}}}.applyTo(before)
	text := ""
	for _, item := range after {
		text += fmt.Sprintf("%s%.0f ", item.ID, item.Progress)
	}
	if text != "c5 a0 x0 y0 " {
		t.Error(text)
	}
	if got := (listChanges{Data: before[:1]}).applyTo(before); len(got) != 1 {
		t.Error("a whole list replaces the old one")
	}
}

func TestCompleteChanges(t *testing.T) {
	task := Task{StartPlanned: "2026-06-01T12:00:00Z", FinishPlanned: "2026-06-06T12:00:00Z", DurationDays: 5, ManCostPlanned: 300}
	for _, c := range []struct {
		changes map[string]any
		want    string // of start, finish, days, material; empty for a refusal
	}{
		{map[string]any{"start_date_planned": storedDay(20610)}, "2026-06-06 2026-06-11 <nil> <nil>"},
		{map[string]any{"duration_days": 9}, " 2026-06-10 9 <nil>"},
		{map[string]any{"finish_date_planned": "2026-06-04T12:00:00Z"}, " 2026-06-04 3 <nil>"},
		{map[string]any{"finish_date_planned": "2026-06-20T12:00:00Z", "duration_days": 4}, "2026-06-16 2026-06-20 4 <nil>"},
		{map[string]any{"cost_planned": 1000.0}, "  <nil> 700"},
		{map[string]any{"cost_planned": 100.0}, ""},
		{map[string]any{"finish_date_planned": "2026-05-01T12:00:00Z"}, ""},
	} {
		err := completeChanges(task, c.changes)
		start, _ := c.changes["start_date_planned"].(string)
		finish, _ := c.changes["finish_date_planned"].(string)
		got := fmt.Sprintf("%s %s %v %v", dayText(start), dayText(finish), c.changes["duration_days"], c.changes["item_cost_planned"])
		if (err != nil) != (c.want == "") || (err == nil && got != c.want) {
			t.Errorf("got %q (%v), want %q", got, err, c.want)
		}
	}
}

func TestRemoveControlCodes(t *testing.T) {
	raw, _ := json.Marshal(map[string]string{"title": "Roof\x1b[2J\r\u009b31m\u202e \\u001b ä\n\t\"q\""})
	var got map[string]string
	if err := json.Unmarshal(removeControlCodes(raw), &got); err != nil || got["title"] != "Roof[2J31m \\u001b ä\n\t\"q\"" {
		t.Errorf("%q %v", got["title"], err)
	}
	random := rand.New(rand.NewSource(1))
	for i := 0; i < 5000; i++ { // whatever the text is, the answer stays readable
		text := make([]rune, 8)
		for j := range text {
			text[j] = []rune("\\u001b\x1b\r\n\"9ä\u009b")[random.Intn(13)]
		}
		raw, _ := json.Marshal(string(text))
		var back string
		if err := json.Unmarshal(removeControlCodes(raw), &back); err != nil || strings.ContainsAny(back, "\x1b\r\u009b") {
			t.Fatalf("%q became %q: %v", string(text), back, err)
		}
	}
}

func TestMoneyAndText(t *testing.T) {
	got := []string{formatMoney(1234567.4, "USD"), formatMoney(-300, "eur"), formatMoney(999, "CHF"), formatMoney(-0.2, "nope!"), formatDifference(5, "GBP"), shorten("Überprüfung", 5)}
	if want := []string{"$1,234,567", "-€300", "CHF 999", "€0", "+£5", "Über…"}; !slices.Equal(got, want) {
		t.Error(got)
	}
	tasks := readTasks(t, `{"id":"a","cost_planned":1,"currency":"EUR"}`, `{"id":"b","cost_planned":1,"currency":"USD"}`, `{"id":"c","item_cost_actual":1,"currency":"usd"}`, `{"id":"d","currency":"CHF"}`)
	if got := currenciesOf(tasks); !slices.Equal(got, []string{"USD", "EUR"}) {
		t.Error(got)
	}
}

func TestParseCommandLine(t *testing.T) {
	for line, want := range map[string][]string{
		`touch "My new task" -d 5`:   {"touch", "My new task", "-d", "5"},
		`mv @a 'It "works"'  `:       {"mv", "@a", `It "works"`},
		`set @a title="x y" cost=""`: {"set", "@a", "title=x y", "cost="},
		`note @a ""`:                 {"note", "@a", ""},
		"  ":                         nil,
	} {
		if got := parseCommandLine(line); !slices.Equal(got, want) {
			t.Errorf("%s: %q", line, got)
		}
	}
}

func TestVersionsAndChecksum(t *testing.T) {
	for _, c := range []struct {
		version, current string
		want             bool
	}{{"v0.10.0", "v0.9.9", true}, {"v0.4.0", "v0.4.0", false}, {"v0.3.0", "v0.4.0", false}, {"nightly", "v0.4.0", false}} {
		if isNewer(c.version, c.current) != c.want {
			t.Errorf("%+v", c)
		}
	}
	if checkDigest([]byte("abc"), "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") != nil ||
		checkDigest([]byte("abd"), "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") == nil || checkDigest([]byte("abc"), "") == nil {
		t.Error("checksum")
	}
}

func TestSignIn_IgnoresCallsWithoutItsState(t *testing.T) {
	received := make(chan signIn, 1)
	handler := receiveSignIn("secret", received)
	ask := func(query string) int {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/callback?"+query, nil))
		return w.Code
	}
	if ask("state=guess&token=evil") != 400 || ask("token=evil") != 400 || ask("state=secret") != 400 || ask("state=secret&token=mine") != 200 {
		t.Error("answers")
	}
	ask("state=secret&token=late") // must not block
	if got := <-received; got.token != "mine" {
		t.Error(got)
	}
}

// run runs commands against a stand-in for the API and returns what they print and what they send.
func run(t *testing.T, answers map[string]string, lines ...string) (output string, sent []string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			body, _ := io.ReadAll(r.Body)
			sent = append(sent, r.Method+" "+r.URL.Path+" "+string(body))
		}
		answer, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			answer = "{}"
		}
		if status, body, isError := strings.Cut(answer, "!"); isError {
			code := 0
			fmt.Sscan(status, &code)
			w.WriteHeader(code)
			answer = body
		}
		fmt.Fprint(w, answer)
	}))
	defer server.Close()
	t.Setenv("HOME", t.TempDir())
	exitCode = 0

	read, write, _ := os.Pipe()
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = write, write
	text := make(chan string)
	go func() { data, _ := io.ReadAll(read); text <- string(data) }()
	cfg, pctx := &Config{BaseURL: server.URL, Token: "t"}, &PathContext{ActiveSpace: &SpaceInfo{ID: "s", TenantID: "org", Name: "Roof"}}
	for _, line := range lines {
		runLine(cfg, pctx, line)
	}
	os.Stdout, os.Stderr = stdout, stderr
	write.Close()
	return <-text, sent
}

func TestCommands_SendWhatTheAPIExpects(t *testing.T) {
	list := map[string]string{"GET /api/containers": `{"data":[
		{"id":"aaa","title":"Frame","type":"task","predecessors":["zzz"],"start_date_planned":"2026-06-01T12:00:00Z","finish_date_planned":"2026-06-06T12:00:00Z","duration_days":5},
		{"id":"bbb","title":"Timber","type":"task"},
		{"id":"ccc","title":"Site","type":"kanban"},
		{"id":"ddd","title":"Fence","type":"task","parent_id":"ccc"}]}`,
		"POST /api/containers": `{"id":"new"}`}
	for line, want := range map[string]string{
		`ln @timber @frame`:             `PUT /api/containers/aaa {"predecessors":["zzz","bbb"]}`,
		`ln -d @zzz @frame`:             ``, // not visible here
		`shift +2d @frame`:              `PUT /api/containers/aaa {"finish_date_planned":"2026-06-08T12:00:00Z","start_date_planned":"2026-06-03T12:00:00Z"}`,
		`done @frame`:                   `PUT /api/containers/aaa {"progress":100}`,
		`mv @fence /`:                   `POST /api/containers/ddd/reparent {"new_parent_id":null}`,
		`mv @fence "New fence"`:         `PUT /api/containers/ddd {"title":"New fence"}`,
		`echo "it's wet" >> @timber`:    `PUT /api/containers/bbb {"description":"it's wet"}`,
		`mkdir Garden`:                  `POST /api/containers {"duration_days":0,"progress":0,"space_id":"s","tenant_id":"org","title":"Garden","type":"kanban"}`,
		`touch Gate -d 3 -s 2026-06-01`: `POST /api/containers {"duration_days":3,"finish_date_planned":"2026-06-04T12:00:00Z","progress":0,"space_id":"s","start_date_planned":"2026-06-01T12:00:00Z","tenant_id":"org","title":"Gate","type":"task"}`,
		`touch Gate -d many`:            ``,
		`rm @site`:                      ``, // something is inside
		`rm -r @site`:                   `DELETE /api/containers/ccc `,
		`rm @f`:                         ``, // two fit
		`chmod 150 @frame`:              ``,
		`done @site`:                    ``,
		`risk log "Storm" -l 4 -i 5 -task @frame -cost 900`: `POST /api/spaces/s/risks {"container_id":"aaa","financial_impact":900,"impact":5,"likelihood":4,"title":"Storm"}`,
		`risk log "Storm" -l 9 -i 5`:                        ``,
	} {
		output, sent := run(t, list, line)
		if got := strings.Join(sent, "\n"); got != want {
			t.Errorf("%s\n sent %s\n want %s\n%s", line, got, want, output)
		}
		if (want == "") != (exitCode != 0) {
			t.Errorf("%s: exit code %d\n%s", line, exitCode, output)
		}
	}
}

func TestRisks(t *testing.T) {
	answers := map[string]string{
		"GET /api/containers":          `{"data":[{"id":"aaa","title":"Frame","currency":"USD","cost_planned":5}]}`,
		"GET /api/spaces/s/risks":      `[{"id":"r1","title":"Storm","container_id":"aaa","likelihood":4,"impact":5,"score":20,"status":"identified","financial_impact":10000,"expected_delay_days":6},{"id":"r2","title":"Old","likelihood":5,"impact":5,"score":25,"status":"closed","financial_impact":9}]`,
		"GET /api/spaces/s/prediction": `{"prediction":{"risk_register":[{"container_id":"aaa","risk_level":"high","likelihood":0.8,"signals":{"criticality":0.4,"overdue":0.9}}]}}`,
	}
	output, _ := run(t, answers, "risk")
	for _, want := range []string{"Storm", "1 open. Expected loss $7,000, at most $10,000. Expected delay 4.2 days.", "80%", "overdue"} {
		if !strings.Contains(output, want) {
			t.Errorf("%q is missing in\n%s", want, output)
		}
	}
	if strings.Contains(output, "Old") {
		t.Error("closed risks are not listed")
	}
	if _, sent := run(t, answers, "risk set storm closed -review 2026-07-01"); !slices.Equal(sent, []string{`PUT /api/risks/r1 {"review_date":"2026-07-01T12:00:00Z","status":"closed"}`}) {
		t.Error(sent)
	}
	answers["GET /api/spaces/s/prediction"] = `404!{"error":"none yet"}`
	if output, _ = run(t, answers, "risk"); exitCode != 0 || !strings.Contains(output, "Nothing to show") {
		t.Error("a missing forecast is no error: " + output)
	}
}

func TestCommands_ExplainRefusals(t *testing.T) {
	list := `{"data":[{"id":"aaa","title":"Frame","start_date_planned":"2026-06-01T12:00:00Z"}]}`
	output, _ := run(t, map[string]string{"GET /api/containers": list, "PUT /api/containers/aaa": `409!{"error":"scheduling conflict detected","conflicts":[{"message":"Roof is fixed"}]}`}, "shift 3 @frame")
	if !strings.Contains(output, "Roof is fixed") || exitCode != 1 {
		t.Error(output)
	}
	if output, _ = run(t, map[string]string{"GET /api/containers": `401!{"error":"token"}`}, "ls"); !strings.Contains(output, "`login`") {
		t.Error(output)
	}
	output, _ = run(t, map[string]string{"GET /api/containers": list}, "set @frame planned=500")
	if !strings.Contains(output, "only admins") {
		t.Error("the API dropped the cost, but nothing was said: " + output)
	}
}

func TestEveryCommandWorksWithAnEmptyWorkspace(t *testing.T) {
	for _, c := range commands {
		if slices.Contains([]string{"login", "logout", "update", "repl", "clear"}, c.names[0]) {
			continue
		}
		for _, args := range []string{"", " @x", " -a"} {
			run(t, map[string]string{"GET /api/user/spaces": "[]"}, c.names[0]+args) // must not panic
		}
	}
}
