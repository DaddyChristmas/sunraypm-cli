// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ─── EARNED VALUE ───────────────────────────────────────────────────────────

// indexText shows an index in the colors of the web app, judged by the two decimals shown.
func indexText(index *float64, hasBasis bool) string {
	if index == nil {
		return paint(colorGray, "–")
	}
	color, text := colorRed, fmt.Sprintf("%.2f", *index)
	switch shown := math.Round(*index*100) / 100; {
	case !hasBasis:
		color = colorGray
	case shown >= 1:
		color = colorGreen
	case shown >= 0.85:
		color = colorYellow
	}
	return paint(color, text)
}

func differenceText(amount float64, currency string) string {
	text := formatDifference(amount, currency)
	switch {
	case math.Round(amount) == 0:
		return text
	case amount > 0:
		return paint(colorGreen, text)
	}
	return paint(colorRed, text)
}

// evmNotes is what the reader has to know about how the figures came about.
func evmNotes(m evmMetrics, currencies []string) []string {
	var notes []string
	if m.BAC == 0 && m.AC == 0 {
		notes = append(notes, "There are no costs yet, or you may not see them.")
	}
	if m.EstimatedCount > 0 {
		notes = append(notes, fmt.Sprintf("No actual cost was entered for %d of %d tasks. It is assumed to follow their progress.", m.EstimatedCount, m.TaskCount))
	}
	if m.UndatedCount > 0 {
		notes = append(notes, fmt.Sprintf("%d task(s) with costs have no dates and are spread over the whole project.", m.UndatedCount))
	}
	if len(currencies) > 1 {
		notes = append(notes, fmt.Sprintf("Costs in %s are added up without conversion and shown in %s.", strings.Join(currencies, ", "), currencies[0]))
	}
	return notes
}

func printNotes(notes []string) {
	for _, note := range notes {
		fmt.Printf("  %s\n", paint(colorGray, note))
	}
	if len(notes) > 0 {
		fmt.Println()
	}
}

func handleEVM(cfg Config, pctx *PathContext, args []string) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	m := getEvmMetrics(tasks, time.Now())
	if hasFlag(args, "--json", "-j") {
		printJSON(m)
		return
	}
	money := func(amount float64) string { return formatMoney(amount, m.Currency) }
	heading("Earned value", pctx.ActiveSpace.Name)
	t := newTable("FIGURE", "", "VALUE")
	t.add("Budget at completion", "BAC", money(m.BAC))
	t.add("Planned value", "PV", money(m.PV))
	t.add("Earned value", "EV", money(m.EV))
	t.add("Actual cost", "AC", money(m.AC))
	t.add("Cost variance", "CV", differenceText(m.CV, m.Currency))
	t.add("Schedule variance", "SV", differenceText(m.SV, m.Currency))
	t.add("Cost performance index", "CPI", indexText(m.CPI, m.HasRecordedCosts))
	t.add("Schedule performance index", "SPI", indexText(m.SPI, true))
	t.add("Estimate at completion", "EAC", money(m.EAC))
	t.add("Variance at completion", "VAC", differenceText(m.VAC, m.Currency))
	t.print()
	fmt.Println()
	printNotes(evmNotes(m, currenciesOf(tasks)))
}

func fetchHistory(cfg Config, space *SpaceInfo) ([]progressEvent, error) {
	answer, err := fetch[struct {
		Events []progressEvent `json:"events"`
	}](cfg, "/api/spaces/"+url.PathEscape(space.ID)+"/progress-history")
	return answer.Events, err
}

const chartHeight = 12

// drawCurve draws planned value, earned value and actual cost, one column per point.
func drawCurve(points []curvePoint, currency string) []string {
	top := 0.0
	for _, point := range points {
		top = max(top, point.PV, point.EV, point.AC)
	}
	if top == 0 {
		return nil
	}
	rows := make([][]string, chartHeight+1) // from the bottom up
	for i := range rows {
		rows[i] = slices.Repeat([]string{" "}, len(points))
	}
	for column, point := range points {
		put := func(value float64, mark string) { rows[int(math.Round(value/top*chartHeight))][column] = mark }
		put(point.PV, paint(colorGray, "·"))
		if point.isKnown { // what was achieved covers what was spent where both are the same
			put(point.AC, paint(colorRed, "x"))
			put(point.EV, paint(colorGreen, "o"))
		}
	}
	var lines []string
	for i, row := range slices.Backward(rows) {
		label := ""
		if i%4 == 0 {
			label = formatMoney(top*float64(i)/chartHeight, currency)
		}
		lines = append(lines, fmt.Sprintf("  %12s ┤%s", label, strings.Join(row, "")))
	}
	first, last := formatDay(points[0].day), formatDay(points[len(points)-1].day)
	gap := max(1, len(points)-len(first)-len(last))
	return append(lines, fmt.Sprintf("  %12s  %s%s%s", "", first, strings.Repeat(" ", gap), last))
}

func handleSCurve(cfg Config, pctx *PathContext) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	events, err := fetchHistory(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the history: %v", err)
		return
	}
	currency := mainCurrency(tasks)
	points := getSCurve(tasks, events, time.Now())
	lines := drawCurve(points, currency)
	heading("S-curve", pctx.ActiveSpace.Name)
	if lines == nil {
		fmt.Print("  There is nothing to draw: no task has both dates and costs.\n\n")
		return
	}
	fmt.Println(strings.Join(lines, "\n"))
	fmt.Printf("\n  %s planned (PV)   %s earned (EV)   %s spent (AC)\n\n", paint(colorGray, "·"), paint(colorGreen, "o"), paint(colorRed, "x"))
	m := getEvmMetrics(tasks, time.Now())
	fmt.Printf("  Today: PV %s, EV %s, AC %s\n\n", formatMoney(m.PV, currency), formatMoney(m.EV, currency), formatMoney(m.AC, currency))
	printNotes(evmNotes(m, currenciesOf(tasks)))
}

// ─── EXCEPTIONS ─────────────────────────────────────────────────────────────

type exceptionValues struct {
	Planned     float64  `json:"planned"`
	Actual      float64  `json:"actual"`
	OverrunPct  float64  `json:"overrun_pct"`
	Currency    string   `json:"currency"`
	Days        float64  `json:"days"`
	Progress    float64  `json:"progress"`
	ExpectedPct float64  `json:"expected_pct"`
	Count       int      `json:"count"`
	WaitingFor  []string `json:"waiting_for"`
	Score       int      `json:"score"`
	Status      string   `json:"status"`
}

type spaceException struct {
	Kind        string          `json:"kind"`
	Severity    string          `json:"severity"`
	ContainerID string          `json:"container_id"`
	Title       string          `json:"title"`
	Values      exceptionValues `json:"values"`
}

type exceptionReport struct {
	Limits     map[string]int   `json:"limits"`
	Exceptions []spaceException `json:"exceptions"`
}

// exceptionLimits are the limits of a workspace in the order they are shown.
var exceptionLimits = []struct{ key, label string }{
	{"cost_overrun_pct", "Cost overrun (%)"},
	{"progress_lag_pct", "Progress lag (points)"},
	{"overdue_critical_days", "Critically overdue (days)"},
	{"revisions", "Reopened (times)"},
	{"risk_score", "Risk score"},
}

func severityText(severity string) string {
	return paint(map[string]string{"critical": colorRed, "warning": colorYellow, "attention": colorCyan}[severity], severity)
}

// describe words an exception: its kind and the figures behind it.
func (e spaceException) describe() (label, detail string) {
	v := e.Values
	switch e.Kind {
	case "cost_overrun":
		return "Cost overrun", fmt.Sprintf("%.0f%% above plan (%s instead of %s)", v.OverrunPct, formatMoney(v.Actual, v.Currency), formatMoney(v.Planned, v.Currency))
	case "overdue":
		return "Overdue", fmt.Sprintf("%.0f day(s) overdue, %.0f%% done", v.Days, v.Progress)
	case "progress_lag":
		return "Behind schedule", fmt.Sprintf("%.0f%% done, %.0f%% expected by now", v.Progress, v.ExpectedPct)
	case "reopened":
		return "Reopened repeatedly", fmt.Sprintf("%d times, %.0f%% done", v.Count, v.Progress)
	case "blocked":
		return "Blocked", "waiting for " + strings.Join(v.WaitingFor, ", ")
	case "high_risk":
		return "High risk", fmt.Sprintf("score %d, %s", v.Score, v.Status)
	case "risk_review":
		return "Risk review missed", fmt.Sprintf("%.0f day(s) ago", v.Days)
	}
	return e.Kind, "" // a newer API than this program
}

func fetchExceptions(cfg Config, space *SpaceInfo) (exceptionReport, error) {
	report, err := fetch[exceptionReport](cfg, "/api/spaces/"+url.PathEscape(space.ID)+"/exceptions")
	if isStatus(err, http.StatusNotFound) {
		err = fmt.Errorf("this server has no exception report yet (%w)", err)
	}
	return report, err
}

func handleMBE(cfg Config, pctx *PathContext, args []string) {
	space, ok := activeSpace(pctx)
	if !ok {
		return
	}
	if len(args) > 0 && args[0] == "limits" {
		handleLimits(cfg, pctx, args[1:])
		return
	}
	if hasFlag(args, "-t") {
		fail("The limits belong to the workspace now. Change them with `mbe limits cost_overrun_pct=15`.")
		return
	}
	report, err := fetchExceptions(cfg, space)
	if err != nil {
		fail("Loading the exceptions: %v", err)
		return
	}
	if hasFlag(args, "--json", "-j") {
		printJSON(report)
		return
	}
	heading("Management by exception", space.Name)
	if len(report.Exceptions) == 0 {
		fmt.Printf("  %s\n\n", paint(colorGreen, "Everything is within the limits."))
	} else {
		t := newTable("SEVERITY", "EXCEPTION", "TASK / RISK", "DETAILS")
		for _, exception := range report.Exceptions {
			label, detail := exception.describe()
			t.add(severityText(exception.Severity), label, shorten(exception.Title, 32), detail)
		}
		t.print()
		fmt.Println()
	}
	var limits []string
	for _, limit := range exceptionLimits {
		limits = append(limits, fmt.Sprintf("%s: %d", limit.label, report.Limits[limit.key]))
	}
	fmt.Printf("  %s\n\n", paint(colorGray, "Limits: "+strings.Join(limits, ", ")))
}

// handleLimits shows the limits of the workspace, or changes those given as name=number.
func handleLimits(cfg Config, pctx *PathContext, args []string) {
	report, err := fetchExceptions(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the limits: %v", err)
		return
	}
	limits := report.Limits
	for _, arg := range args {
		name, text, _ := strings.Cut(arg, "=")
		value, err := strconv.Atoi(text)
		if _, known := limits[name]; !known || err != nil {
			usage("mbe limits [cost_overrun_pct=20] [progress_lag_pct=30] [overdue_critical_days=7] [revisions=2] [risk_score=15]")
			return
		}
		limits[name] = value
	}
	if len(args) > 0 {
		// The name and the description are always saved, so they are read again first
		spaces, err := fetchAllSpaces(cfg)
		current := slices.IndexFunc(spaces, func(s SpaceInfo) bool { return s.ID == pctx.ActiveSpace.ID })
		if err != nil || current < 0 {
			fail("Loading the workspace: %v", err)
			return
		}
		space := spaces[current]
		_, err = makeRequest(cfg, http.MethodPut, "/api/spaces/"+url.PathEscape(space.ID), map[string]any{
			"name": space.Name, "description": space.Description, "exception_limits": limits,
		})
		if err != nil {
			fail("Saving the limits: %v", err)
			return
		}
		done("Limits saved for everyone in %s.", space.Name)
	}
	t := newTable("LIMIT", "NAME", "VALUE")
	for _, limit := range exceptionLimits {
		t.add(limit.label, limit.key, strconv.Itoa(limits[limit.key]))
	}
	t.print()
}

// ─── CRITICAL PATH ──────────────────────────────────────────────────────────

func handleCPM(cfg Config, pctx *PathContext, args []string) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	showAll := hasFlag(args, "-a", "--all")
	heading("Critical path", pctx.ActiveSpace.Name)
	t := newTable("ID", "TASK", "DATES", "DAYS", "SLACK", "PROGRESS")
	for _, node := range getCriticalPath(tasks) {
		if node.task.isBoard() || (node.slack() > 0 && !showAll) {
			continue
		}
		slack := paint(colorRed, "critical")
		if node.slack() > 0 {
			slack = fmt.Sprintf("%d d", node.slack())
		}
		t.add(paint(colorCyan, node.task.Ref()), shorten(node.task.DisplayTitle(), 36), node.task.dates(),
			fmt.Sprintf("%.0f", node.task.DurationDays), slack, fmt.Sprintf("%.0f%%", node.task.Progress))
	}
	if len(t.rows) == 0 {
		fmt.Print("  There are no tasks yet.\n\n")
		return
	}
	t.print()
	fmt.Printf("\n  %s\n\n", paint(colorGray, "When a critical task slips, the end of the project slips. `cpm -a` shows how far the others can."))
}

// ─── SPRINTS ────────────────────────────────────────────────────────────────

type sprint struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Goal      string `json:"goal"`
	Status    string `json:"status"` // planning, active or completed
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	TaskIDs   idList `json:"task_ids"`
	Snapshot  struct {
		PlannedDays    *float64 `json:"planned_days"`
		CompletedDays  *float64 `json:"completed_days"`
		TasksTotal     *float64 `json:"tasks_total"`
		TasksCompleted *float64 `json:"tasks_completed"`
	} `json:"snapshot"`
}

func fetchSprints(cfg Config, space *SpaceInfo) ([]sprint, error) {
	answer, err := fetch[struct {
		Sprints []sprint `json:"sprints"`
	}](cfg, "/api/spaces/"+url.PathEscape(space.ID)+"/sprints")
	return answer.Sprints, err
}

// tasksOf returns the tasks of a sprint. The progress of masked tasks is unknown and would look
// like a delay, so they are left out.
func (s sprint) tasksOf(tasks []Task) []Task {
	return slices.DeleteFunc(slices.Clone(tasks), func(t Task) bool {
		return t.isMasked() || (!slices.Contains(s.TaskIDs, t.ID) && t.Properties.SprintID != s.ID)
	})
}

func sprintDays(task Task) float64 { return cmp.Or(math.Trunc(task.DurationDays), 1) }

type sprintFigures struct{ plannedDays, completedDays, tasksTotal, tasksDone *float64 }

// figures of a running sprint come from its tasks. A finished one keeps those of the day it was
// closed, because its tasks have moved on since.
func (s sprint) figures(tasks []Task) sprintFigures {
	if s.Status == "completed" {
		return sprintFigures{s.Snapshot.PlannedDays, s.Snapshot.CompletedDays, s.Snapshot.TasksTotal, s.Snapshot.TasksCompleted}
	}
	var planned, completed, total, finished float64
	for _, task := range s.tasksOf(tasks) {
		share := min(100, max(0, task.Progress)) / 100
		planned += sprintDays(task)
		completed += sprintDays(task) * share
		total++
		if share == 1 {
			finished++
		}
	}
	return sprintFigures{&planned, &completed, &total, &finished}
}

func numberText(value *float64) string {
	if value == nil {
		return "–"
	}
	return strconv.FormatFloat(math.Round(*value*10)/10, 'f', -1, 64)
}

func handleSprint(cfg Config, pctx *PathContext, args []string) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	sprints, err := fetchSprints(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the sprints: %v", err)
		return
	}
	rank := func(s sprint) int { return slices.Index([]string{"active", "planning", "completed"}, s.Status) }
	slices.SortStableFunc(sprints, func(a, b sprint) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.StartDate, a.StartDate))
	})
	showAll := hasFlag(args, "-a", "--all")
	heading("Sprints", pctx.ActiveSpace.Name)
	t := newTable("SPRINT", "STATUS", "DATES", "DONE", "TASK DAYS", "TASKS")
	velocity, measured := 0.0, 0
	for _, s := range sprints {
		f := s.figures(tasks)
		if s.Status == "completed" {
			if f.completedDays != nil {
				velocity += *f.completedDays
				measured++
			}
			if !showAll {
				continue
			}
		}
		share := "–"
		if f.plannedDays != nil && f.completedDays != nil && *f.plannedDays > 0 {
			percent := *f.completedDays / *f.plannedDays * 100
			share = fmt.Sprintf("%s %3.0f%%", progressBar(percent), percent)
		}
		t.add(shorten(s.Name, 32), s.Status, dayText(s.StartDate)+" → "+dayText(s.EndDate), share,
			numberText(f.completedDays)+" of "+numberText(f.plannedDays), numberText(f.tasksDone)+" of "+numberText(f.tasksTotal))
	}
	if len(t.rows) == 0 {
		fmt.Println("  No sprint is planned or running. `sprint -a` shows the finished ones.")
	} else {
		t.print()
	}
	if measured > 0 {
		fmt.Printf("\n  Velocity: %.1f task days per sprint (average of %d finished)\n", velocity/float64(measured), measured)
	}
	fmt.Println()
}

type burndownDay struct {
	day              int
	remaining, ideal float64
}

// getBurndown returns the task days that were left at the end of each day of a sprint until today.
// It counts the tasks that are in the sprint now, also for the days before they were added.
func getBurndown(s sprint, tasks []Task, events []progressEvent, now time.Time) []burndownDay {
	start, hasStart := readDay(s.StartDate)
	end, hasEnd := readDay(s.EndDate)
	if !hasStart || !hasEnd || end < start {
		return nil
	}
	history, today := groupEvents(events), dayOf(now)
	var days []burndownDay
	for day := start; day <= min(max(end, start), today); day++ {
		point := burndownDay{day: day}
		total := 0.0
		for _, task := range s.tasksOf(tasks) {
			progress := task.Progress
			if day < today {
				var since *int
				if from, ok := readDay(firstNonEmpty(task.StartActual, task.StartPlanned)); ok {
					since = &from
				}
				progress = history.valueAt(task.ID, "progress", progress, since, day)
			}
			total += sprintDays(task)
			point.remaining += sprintDays(task) * (1 - min(100, max(0, progress))/100)
		}
		point.ideal = total * float64(end-day) / float64(end-start+1)
		days = append(days, point)
	}
	return days
}

func handleBurndown(cfg Config, pctx *PathContext, args []string) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	sprints, err := fetchSprints(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the sprints: %v", err)
		return
	}
	events, err := fetchHistory(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the history: %v", err)
		return
	}
	name := strings.ToLower(strings.Join(args, " "))
	found := false
	for _, s := range sprints {
		if (name == "" && s.Status != "active") || !strings.Contains(strings.ToLower(s.Name), name) {
			continue
		}
		found = true
		heading("Burndown", s.Name)
		days := getBurndown(s, tasks, events, time.Now())
		if len(days) == 0 || days[0].ideal == 0 && days[0].remaining == 0 {
			fmt.Print("  This sprint has no tasks yet, or has not started.\n\n")
			continue
		}
		printBurndown(days)
	}
	if !found {
		fmt.Println("No such sprint is running. `sprint -a` lists all of them.")
	}
}

func printBurndown(days []burndownDay) {
	const width = 40
	top := 0.0
	for _, day := range days {
		top = max(top, day.remaining, day.ideal)
	}
	for _, day := range days {
		color := colorGreen
		if day.remaining > day.ideal {
			color = colorYellow
		}
		length := int(math.Round(day.remaining / top * width))
		bar := []rune(strings.Repeat("█", length) + strings.Repeat(" ", width+1-length))
		left, right := splitAt(bar, int(math.Round(day.ideal/top*width)))
		fmt.Printf("  %s  %s│%s  %.1f days left\n", formatDay(day.day), paint(color, left), paint(color, right), day.remaining)
	}
	fmt.Printf("\n  %s\n\n", paint(colorGray, "│ marks an even pace. Counted with the tasks that are in the sprint today."))
}

// splitAt leaves out the character at a position, where a mark goes.
func splitAt(text []rune, position int) (left, right string) {
	return string(text[:position]), string(text[position+1:])
}

// ─── PEOPLE ─────────────────────────────────────────────────────────────────

func nameList(ids []string, names map[string]string) string {
	var list []string
	for _, id := range ids {
		list = append(list, firstNonEmpty(names[id], id))
	}
	return firstNonEmpty(strings.Join(list, ", "), "–")
}

// handleRACI shows who is responsible for a task and everything inside it. sunRay keeps no record
// of who is accountable, consulted or informed, so nothing is claimed about them.
func handleRACI(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 {
		usage("raci <@task or @container>")
		return
	}
	task, tasks, ok := activeTask(cfg, pctx, args[0])
	if !ok {
		return
	}
	names := memberNames(cfg, pctx.ActiveSpace.TenantID)
	heading("Responsible people", task.DisplayTitle())
	t := newTable("ID", "TASK", "RESPONSIBLE", "PROGRESS")
	for _, item := range withDescendants(tasks, task.ID) {
		t.add(paint(colorCyan, item.Ref()), shorten(item.DisplayTitle(), 40), nameList(item.Assignees, names), fmt.Sprintf("%.0f%%", item.Progress))
	}
	t.print()
	fmt.Printf("\n  %s\n\n", paint(colorGray, "Accountable, consulted and informed people are not recorded in sunRay."))
}

type userLoad struct {
	UserID         string  `json:"user_id"`
	UserName       string  `json:"user_name"`
	SnapshotDate   string  `json:"snapshot_date"`
	OpenTasks      int     `json:"open_task_count"`
	OverdueTasks   int     `json:"overdue_task_count"`
	BlockingOthers int     `json:"blocking_others_count"`
	BlockedBy      int     `json:"blocked_by_count"`
	Score          float64 `json:"load_score"`
	Level          string  `json:"load_level"`
}

func handleWorkload(cfg Config, pctx *PathContext) {
	space, ok := activeSpace(pctx)
	if !ok {
		return
	}
	type loads struct {
		Data []userLoad `json:"data"`
	}
	answer, err := fetch[loads](cfg, "/api/tenants/"+url.PathEscape(space.TenantID)+"/cognitive-load")
	title, isOwn := "Workload of the team", false
	if isStatus(err, http.StatusForbidden) { // only the team's managers see everyone
		title, isOwn = "Your workload", true
		answer, err = fetch[loads](cfg, "/api/user/cognitive-load")
	}
	if err != nil {
		fail("Loading the workload: %v", err)
		return
	}
	heading(title, firstNonEmpty(space.TenantName, space.Name))
	if len(answer.Data) == 0 {
		fmt.Print("  Nothing has been worked out yet. It is updated once a day for people who agreed to it.\n\n")
		return
	}
	t := newTable("LOAD", "LEVEL", "OPEN", "OVERDUE", "BLOCKED", "HOLDS UP OTHERS", map[bool]string{true: "DAY", false: "PERSON"}[isOwn])
	for _, load := range answer.Data {
		last := firstNonEmpty(load.UserName, load.UserID)
		if isOwn {
			last = dayText(load.SnapshotDate)
		}
		t.add(progressBar(load.Score*100)+fmt.Sprintf(" %3.0f%%", load.Score*100), levelText(load.Level), strconv.Itoa(load.OpenTasks),
			strconv.Itoa(load.OverdueTasks), strconv.Itoa(load.BlockedBy), strconv.Itoa(load.BlockingOthers), last)
	}
	t.print()
	fmt.Println()
}

// ─── REPORT ─────────────────────────────────────────────────────────────────

// markdownCell keeps text that people entered from breaking a table or adding markup.
var markdownCell = strings.NewReplacer("|", `\|`, "<", `\<`, ">", `\>`, "\n", " ").Replace

func handleReport(cfg Config, pctx *PathContext) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	space, now := pctx.ActiveSpace, time.Now()
	m := getEvmMetrics(tasks, now)
	exceptions, exceptionError := fetchExceptions(cfg, space)
	risks, riskError := fetchRisks(cfg, space)
	money := func(amount float64) string { return formatMoney(amount, m.Currency) }
	index := func(value *float64) string {
		if value == nil {
			return "–"
		}
		return fmt.Sprintf("%.2f", *value)
	}
	row := func(cells ...string) { fmt.Println("| " + strings.Join(cells, " | ") + " |") }

	states, today := taskStates(tasks), dayOf(now)
	var work []Task
	count, overdue := map[string]int{}, 0
	for _, task := range costTasks(tasks) {
		work = append(work, task)
		count[states[task.ID]]++
		if isOverdue(task, today) {
			overdue++
		}
	}

	fmt.Printf("# Project status: %s\n\n%s\n\n", markdownCell(space.Name), now.Format("2006-01-02 15:04 MST"))
	fmt.Printf("%d tasks: %d done, %d in progress, %d blocked, %d to do. %d overdue.\n\n## Earned value\n\n",
		len(work), count[stateDone], count[stateInProgress], count[stateBlocked], count[stateTodo], overdue)
	row("Figure", "Value")
	row("---", "---")
	for _, line := range [][2]string{
		{"Budget at completion (BAC)", money(m.BAC)}, {"Planned value (PV)", money(m.PV)}, {"Earned value (EV)", money(m.EV)},
		{"Actual cost (AC)", money(m.AC)}, {"Cost performance index (CPI)", index(m.CPI)}, {"Schedule performance index (SPI)", index(m.SPI)},
		{"Estimate at completion (EAC)", money(m.EAC)}, {"Variance at completion (VAC)", formatDifference(m.VAC, m.Currency)},
	} {
		row(line[0], line[1])
	}
	for _, note := range evmNotes(m, currenciesOf(tasks)) {
		fmt.Printf("\n%s\n", note)
	}

	fmt.Print("\n## Exceptions\n\n")
	switch {
	case exceptionError != nil:
		fmt.Printf("Could not be loaded: %v\n", exceptionError)
	case len(exceptions.Exceptions) == 0:
		fmt.Println("Everything is within the limits.")
	default:
		row("Severity", "Exception", "Task / risk", "Details")
		row("---", "---", "---", "---")
		for _, exception := range exceptions.Exceptions {
			label, detail := exception.describe()
			row(exception.Severity, label, markdownCell(exception.Title), markdownCell(detail))
		}
	}

	fmt.Print("\n## Risks\n\n")
	if riskError != nil {
		fmt.Printf("Could not be loaded: %v\n", riskError)
	} else {
		exposure := getExposure(risks)
		fmt.Printf("%d open. %s\n", exposure.openCount, exposure.describe(m.Currency))
	}

	fmt.Print("\n## Tasks\n\n")
	row("ID", "Task", "Dates", "Progress", "Planned cost", "State")
	row("---", "---", "---", "---", "---", "---")
	for _, task := range work {
		row("`"+task.Ref()+"`", markdownCell(task.DisplayTitle()), task.dates(), fmt.Sprintf("%.0f%%", task.Progress),
			formatMoney(task.plannedCost(), task.Currency), states[task.ID])
	}
}

func handleExport(cfg Config, pctx *PathContext, args []string) {
	path := "/api/user/export"
	if !slices.Contains(args, "user") && !slices.Contains(args, "gdpr") {
		space, ok := activeSpace(pctx)
		if !ok {
			return
		}
		if !hasFlag(args, "--json", "-j") && !slices.Contains(args, "json") {
			handleReport(cfg, pctx)
			return
		}
		path = "/api/containers?" + url.Values{"space_id": {space.ID}, "tenant_id": {space.TenantID}}.Encode()
	}
	answer, err := fetch[json.RawMessage](cfg, path)
	if err != nil {
		fail("Exporting: %v", err)
		return
	}
	printJSON(answer)
}
