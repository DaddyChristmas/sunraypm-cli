// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// ─── LOGGED RISKS ───────────────────────────────────────────────────────────

type risk struct {
	ID              string  `json:"id"`
	ContainerID     string  `json:"container_id"`
	Title           string  `json:"title"`
	Description     string  `json:"description"`
	Category        string  `json:"category"`
	Likelihood      int     `json:"likelihood"`
	Impact          int     `json:"impact"`
	Score           int     `json:"score"`
	FinancialImpact float64 `json:"financial_impact"`
	FinancialHidden bool    `json:"financial_hidden"` // the amount is not shown to this person
	DelayDays       float64 `json:"expected_delay_days"`
	Status          string  `json:"status"`
	MitigationPlan  string  `json:"mitigation_plan"`
	ReviewDate      string  `json:"review_date"`
}

func (r risk) isOpen() bool { return r.Status != "closed" }

func riskLevel(score int) string {
	switch {
	case score >= 15:
		return "high"
	case score >= 8:
		return "medium"
	}
	return "low"
}

func levelText(level string) string {
	return paint(map[string]string{"high": colorRed, "medium": colorYellow, "low": colorGreen}[level], level)
}

// riskProbability is the chance of occurring for each step of the likelihood scale.
var riskProbability = map[int]float64{1: 0.1, 2: 0.3, 3: 0.5, 4: 0.7, 5: 0.9}

type riskExposure struct {
	expectedLoss, maxLoss, delayDays float64
	openCount                        int
	isHidden                         bool
}

func getExposure(risks []risk) riskExposure {
	var exposure riskExposure
	for _, r := range risks {
		exposure.isHidden = exposure.isHidden || r.FinancialHidden
		if !r.isOpen() {
			continue
		}
		exposure.openCount++
		exposure.maxLoss += r.FinancialImpact
		exposure.expectedLoss += r.FinancialImpact * riskProbability[r.Likelihood]
		exposure.delayDays += r.DelayDays * riskProbability[r.Likelihood]
	}
	return exposure
}

func (e riskExposure) describe(currency string) string {
	loss := fmt.Sprintf("Expected loss %s, at most %s.", formatMoney(e.expectedLoss, currency), formatMoney(e.maxLoss, currency))
	if e.isHidden {
		loss = "You may not see the amounts."
	}
	return fmt.Sprintf("%s Expected delay %.1f days.", loss, e.delayDays)
}

func fetchRisks(cfg Config, space *SpaceInfo) ([]risk, error) {
	return fetch[[]risk](cfg, "/api/spaces/"+url.PathEscape(space.ID)+"/risks")
}

// findRisk finds a risk by the start of its id or a part of its title, if only one fits.
func findRisk(ref string, risks []risk) (risk, error) {
	query := strings.ToLower(strings.TrimPrefix(ref, "@"))
	var found []risk
	for _, r := range risks {
		if query != "" && (strings.HasPrefix(r.ID, query) || strings.Contains(strings.ToLower(r.Title), query)) {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		return risk{}, fmt.Errorf("%q fits %d risks, use the id from `risk ls`", ref, len(found))
	}
	return found[0], nil
}

// ─── FORECAST ───────────────────────────────────────────────────────────────

// riskSignals are what the forecast is based on, as shares from 0 to 1.
type riskSignals struct {
	Criticality   float64 `json:"criticality"`
	Slip          float64 `json:"slip"`
	Velocity      float64 `json:"vel_z"`
	Overdue       float64 `json:"overdue"`
	ScopeComplete bool    `json:"scope_complete"`
	CostOverrun   float64 `json:"cost_overrun"`
	Stalls        int     `json:"stalls"`
	Successors    int     `json:"successors"`
}

type riskForecast struct {
	ContainerID string      `json:"container_id"`
	RiskLevel   string      `json:"risk_level"`
	Likelihood  float64     `json:"likelihood"`
	Impact      float64     `json:"impact"`
	P80Finish   string      `json:"p80_finish"`
	Signals     riskSignals `json:"signals"`
}

// mainReason names the strongest signal.
func (s riskSignals) mainReason() string {
	reasons := []struct {
		text     string
		strength float64
	}{
		{"on the critical path", s.Criticality}, {"slipped", s.Slip}, {"unusual pace", s.Velocity},
		{"overdue", s.Overdue}, {"over budget", s.CostOverrun},
	}
	strongest := slices.MaxFunc(reasons, func(a, b struct {
		text     string
		strength float64
	}) int {
		return cmp.Compare(a.strength, b.strength)
	})
	if strongest.strength == 0 {
		return "–"
	}
	return strongest.text
}

func fetchForecast(cfg Config, space *SpaceInfo) ([]riskForecast, error) {
	answer, err := fetch[struct {
		Prediction struct {
			RiskRegister []riskForecast `json:"risk_register"`
		} `json:"prediction"`
	}](cfg, "/api/spaces/"+url.PathEscape(space.ID)+"/prediction")
	if isStatus(err, http.StatusNotFound) { // nothing worked out yet
		return nil, nil
	}
	return answer.Prediction.RiskRegister, err
}

// ─── COMMANDS ───────────────────────────────────────────────────────────────

const riskUsage = `risk [ls|top|matrix]                     Logged risks and the forecast
       risk inspect <@task>                     Everything known about the risk of a task
       risk log "Title" -l <1-5> -i <1-5> [-task <@task>] [-c <category>] [-cost <amount>] [-delay <days>] [-review <YYYY-MM-DD>] [-plan "Text"]
       risk set <risk> <status> [-l <1-5>] [-i <1-5>] [-c ...] [-cost ...] [-delay ...] [-review ...] [-plan ...]
       risk rm <risk>
       Status: identified, mitigating, accepted, closed`

func handleRisk(cfg Config, pctx *PathContext, args []string) {
	space, ok := activeSpace(pctx)
	if !ok {
		return
	}
	action := "ls"
	if len(args) > 0 {
		action, args = args[0], args[1:]
	}
	switch action {
	case "ls", "top":
		listRisks(cfg, pctx, action == "top")
	case "matrix":
		printRiskMatrix(cfg, space)
	case "inspect", "show":
		inspectRisk(cfg, pctx, args)
	case "log", "add":
		logRisk(cfg, pctx, args)
	case "set":
		changeRisk(cfg, pctx, args)
	case "rm":
		removeRisk(cfg, space, args)
	default:
		usage(riskUsage)
	}
}

func listRisks(cfg Config, pctx *PathContext, onlySevere bool) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	space, byID := pctx.ActiveSpace, indexTasks(tasks)
	risks, err := fetchRisks(cfg, space)
	if err != nil {
		fail("Loading the risks: %v", err)
		return
	}
	slices.SortStableFunc(risks, func(a, b risk) int { return cmp.Compare(b.Score, a.Score) })
	heading("Logged risks", space.Name)
	t := newTable("ID", "LEVEL", "SCORE", "STATUS", "RISK", "TASK", "REVIEW")
	for _, r := range risks {
		if !r.isOpen() || (onlySevere && riskLevel(r.Score) == "low") {
			continue
		}
		task := "–"
		if item, found := byID[r.ContainerID]; found {
			task = shorten(item.DisplayTitle(), 24)
		}
		t.add(paint(colorCyan, shortID(r.ID)), levelText(riskLevel(r.Score)), fmt.Sprintf("%d (%d×%d)", r.Score, r.Likelihood, r.Impact),
			r.Status, shorten(r.Title, 36), task, firstNonEmpty(dayText(r.ReviewDate), "–"))
	}
	if len(t.rows) == 0 {
		fmt.Println("  None. Log one with: risk log \"Title\" -l 3 -i 4")
	} else {
		t.print()
	}
	exposure := getExposure(risks)
	if exposure.openCount > 0 {
		fmt.Printf("\n  %d open. %s\n", exposure.openCount, exposure.describe(mainCurrency(tasks)))
	}

	forecast, err := fetchForecast(cfg, space)
	if err != nil {
		fail("Loading the forecast: %v", err)
		return
	}
	heading("Forecast", "")
	t = newTable("ID", "LEVEL", "LIKELIHOOD", "MAIN REASON", "TASK")
	for _, item := range forecast {
		task, found := byID[item.ContainerID]
		if !found || (onlySevere && item.RiskLevel == "low") {
			continue
		}
		t.add(paint(colorCyan, task.Ref()), levelText(item.RiskLevel), fmt.Sprintf("%.0f%%", item.Likelihood*100), item.Signals.mainReason(), shorten(task.DisplayTitle(), 40))
	}
	if len(t.rows) == 0 {
		fmt.Println("  Nothing to show. It is worked out regularly where forecasts are turned on.")
	} else {
		t.print()
	}
	fmt.Println()
}

func printRiskMatrix(cfg Config, space *SpaceInfo) {
	risks, err := fetchRisks(cfg, space)
	if err != nil {
		fail("Loading the risks: %v", err)
		return
	}
	count := map[[2]int]int{}
	for _, r := range risks {
		if r.isOpen() {
			count[[2]int{r.Likelihood, r.Impact}]++
		}
	}
	heading("Risk matrix", space.Name+", open risks")
	for likelihood := 5; likelihood >= 1; likelihood-- {
		fmt.Printf("  Likelihood %d │", likelihood)
		for impact := 1; impact <= 5; impact++ {
			text := "  ·  "
			if n := count[[2]int{likelihood, impact}]; n > 0 {
				text = fmt.Sprintf(" %2d  ", n)
			}
			color := map[string]string{"high": colorRed, "medium": colorYellow, "low": colorGreen}[riskLevel(likelihood*impact)]
			fmt.Print(paint(color, text))
		}
		fmt.Println()
	}
	fmt.Printf("  %s└%s\n       Impact       1    2    3    4    5\n\n", strings.Repeat(" ", 13), strings.Repeat("─", 25))
}

func inspectRisk(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 {
		usage("risk inspect <@task>")
		return
	}
	task, _, ok := activeTask(cfg, pctx, args[0])
	if !ok {
		return
	}
	risks, err := fetchRisks(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the risks: %v", err)
		return
	}
	forecast, err := fetchForecast(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the forecast: %v", err)
		return
	}
	heading("Risk of "+task.DisplayTitle(), task.Ref())
	known := false
	for _, r := range risks {
		if r.ContainerID != task.ID || !r.isOpen() {
			continue
		}
		known = true
		fmt.Printf("  %s  %s  score %d, %s\n", levelText(riskLevel(r.Score)), r.Title, r.Score, r.Status)
		if r.MitigationPlan != "" {
			fmt.Printf("    Plan: %s\n", r.MitigationPlan)
		}
	}
	for _, item := range forecast {
		if item.ContainerID != task.ID {
			continue
		}
		known = true
		fmt.Printf("  Forecast: %s, likelihood %.0f%%, impact %.0f%%\n", levelText(item.RiskLevel), item.Likelihood*100, item.Impact*100)
		if item.P80Finish != "" {
			fmt.Printf("  With 80%% certainty done by %s\n", dayText(item.P80Finish))
		}
		fmt.Println()
		t := newTable("SIGNAL", "STRENGTH")
		for _, signal := range []struct {
			name  string
			share float64
		}{
			{"Critical path", item.Signals.Criticality}, {"Slipped", item.Signals.Slip}, {"Unusual pace", item.Signals.Velocity},
			{"Overdue", item.Signals.Overdue}, {"Over budget", item.Signals.CostOverrun},
		} {
			t.add(signal.name, fmt.Sprintf("%s %3.0f%%", progressBar(signal.share*100), signal.share*100))
		}
		t.add("Dates pushed back", fmt.Sprintf("%d times", item.Signals.Stalls))
		t.add("Tasks waiting for it", strconv.Itoa(item.Signals.Successors))
		t.add("Completely described", map[bool]string{true: "yes", false: "no"}[item.Signals.ScopeComplete])
		t.print()
	}
	if !known {
		fmt.Println("  Nothing is logged or forecast for this task.")
	}
	fmt.Println()
}

// riskFields are the options of `risk log` and `risk set` and the fields of the API they fill.
var riskFields = []struct {
	flag, field string
	read        func(string) (any, error)
}{
	{"-l", "likelihood", readStep},
	{"-i", "impact", readStep},
	{"-c", "category", readCategory},
	{"-cost", "financial_impact", readAmount},
	{"-delay", "expected_delay_days", readAmount},
	{"-review", "review_date", readDateOption},
	{"-plan", "mitigation_plan", readText},
}

var riskCategories = []string{"technical", "external", "financial", "operational", "schedule", "legal"}
var riskStatuses = []string{"identified", "mitigating", "accepted", "closed"}

func readStep(text string) (any, error) {
	step, err := strconv.Atoi(text)
	if err != nil || step < 1 || step > 5 {
		return nil, fmt.Errorf("%q is not a number from 1 to 5", text)
	}
	return step, nil
}

func readCategory(text string) (any, error) {
	if !slices.Contains(riskCategories, text) {
		return nil, fmt.Errorf("%q is not one of: %s", text, strings.Join(riskCategories, ", "))
	}
	return text, nil
}

// readRiskOptions returns the fields that were given, and the arguments that are no options.
func readRiskOptions(args []string) (fields map[string]any, taskRef string, rest []string, err error) {
	fields = map[string]any{}
next:
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			rest = append(rest, args[i])
			continue
		}
		flag := args[i]
		if i++; i >= len(args) {
			return nil, "", nil, fmt.Errorf("%s needs a value", flag)
		}
		if flag == "-task" {
			taskRef = args[i]
			continue
		}
		for _, option := range riskFields {
			if option.flag == flag {
				if fields[option.field], err = option.read(args[i]); err != nil {
					return nil, "", nil, fmt.Errorf("%s: %w", flag, err)
				}
				continue next
			}
		}
		return nil, "", nil, fmt.Errorf("unknown option %s", flag)
	}
	return fields, taskRef, rest, nil
}

func logRisk(cfg Config, pctx *PathContext, args []string) {
	fields, taskRef, rest, err := readRiskOptions(args)
	if err != nil {
		fail("%v", err)
		return
	}
	if len(rest) != 1 || fields["likelihood"] == nil || fields["impact"] == nil {
		usage(riskUsage)
		return
	}
	fields["title"] = rest[0]
	if taskRef != "" {
		task, _, ok := activeTask(cfg, pctx, taskRef)
		if !ok {
			return
		}
		fields["container_id"] = task.ID
	}
	if _, err := makeRequest(cfg, http.MethodPost, "/api/spaces/"+url.PathEscape(pctx.ActiveSpace.ID)+"/risks", fields); err != nil {
		fail("Logging the risk: %v", err)
		return
	}
	score := fields["likelihood"].(int) * fields["impact"].(int)
	done("Logged %q with score %d (%s).", rest[0], score, levelText(riskLevel(score)))
}

func changeRisk(cfg Config, pctx *PathContext, args []string) {
	fields, taskRef, rest, err := readRiskOptions(args)
	if err != nil {
		fail("%v", err)
		return
	}
	if len(rest) == 2 && slices.Contains(riskStatuses, rest[1]) {
		fields["status"], rest = rest[1], rest[:1]
	}
	if len(rest) != 1 || (len(fields) == 0 && taskRef == "") {
		usage(riskUsage)
		return
	}
	if taskRef != "" {
		task, _, ok := activeTask(cfg, pctx, taskRef)
		if !ok {
			return
		}
		fields["container_id"] = task.ID
	}
	risks, err := fetchRisks(cfg, pctx.ActiveSpace)
	if err != nil {
		fail("Loading the risks: %v", err)
		return
	}
	r, err := findRisk(rest[0], risks)
	if err != nil {
		fail("%v", err)
		return
	}
	if _, err := makeRequest(cfg, http.MethodPut, "/api/risks/"+url.PathEscape(r.ID), fields); err != nil {
		fail("Saving the risk: %v", err)
		return
	}
	done("Saved %q.", r.Title)
}

func removeRisk(cfg Config, space *SpaceInfo, args []string) {
	if len(args) != 1 {
		usage("risk rm <risk>")
		return
	}
	risks, err := fetchRisks(cfg, space)
	if err != nil {
		fail("Loading the risks: %v", err)
		return
	}
	r, err := findRisk(args[0], risks)
	if err != nil {
		fail("%v", err)
		return
	}
	if _, err := makeRequest(cfg, http.MethodDelete, "/api/risks/"+url.PathEscape(r.ID), nil); err != nil {
		fail("Deleting the risk: %v", err)
		return
	}
	done("Deleted the risk %q.", r.Title)
}
