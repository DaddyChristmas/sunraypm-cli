// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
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

// ─── OPTIONS ────────────────────────────────────────────────────────────────

func hasFlag(args []string, flags ...string) bool {
	return slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(flags, arg) })
}

func readText(text string) (any, error) { return text, nil }

func readAmount(text string) (any, error) {
	amount, err := strconv.ParseFloat(text, 64)
	if err != nil || amount < 0 || math.IsInf(amount, 0) || math.IsNaN(amount) {
		return nil, fmt.Errorf("%q is not an amount", text)
	}
	return amount, nil
}

func readWhole(text string) (any, error) {
	number, err := strconv.Atoi(text)
	if err != nil {
		return nil, fmt.Errorf("%q is not a whole number", text)
	}
	return number, nil
}

func readPercent(text string) (any, error) {
	number, err := strconv.Atoi(strings.TrimSuffix(text, "%"))
	if err != nil || number < 0 || number > 100 {
		return nil, fmt.Errorf("%q is not a percentage from 0 to 100", text)
	}
	return number, nil
}

func readDateOption(text string) (any, error) {
	day, ok := readDay(text)
	if !ok || len(text) != len(dayLayout) {
		return nil, fmt.Errorf("%q is not a date like 2027-03-31", text)
	}
	return storedDay(day), nil
}

// ─── NAVIGATION ─────────────────────────────────────────────────────────────

func handleLs(cfg Config, pctx *PathContext, args []string) {
	if pctx.ActiveSpace == nil {
		handleSpacesList(cfg, args)
		return
	}
	query := ""
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			query = arg
		}
	}
	switch {
	case hasFlag(args, "-kb", "-k", "--kanban"):
		handleKanban(cfg, pctx, query)
		return
	case hasFlag(args, "-gnt", "-g", "--gantt"):
		handleGantt(cfg, pctx, query)
		return
	case hasFlag(args, "-tree", "-t", "--tree"):
		handleTree(cfg, pctx, query)
		return
	}
	all, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	tasks, ok := inScope(pctx, all, query, false)
	if !ok {
		return
	}
	if hasFlag(args, "--json", "-j") {
		printJSON(tasks)
		return
	}
	if len(tasks) == 0 {
		fmt.Println("Nothing here yet. `touch \"Title\"` creates a task.")
		return
	}
	printTasks(tasks, taskStates(all))
}

// inScope returns what is in the container that was given or entered: directly inside, or with
// `deep` everything below it. Without a container it is the whole workspace.
func inScope(pctx *PathContext, tasks []Task, query string, deep bool) ([]Task, bool) {
	id := ""
	if pctx.ActiveParent != nil {
		id = pctx.ActiveParent.ID
	}
	if query != "" {
		task, err := findTask(query, tasks)
		if err != nil {
			fail("%v", err)
			return nil, false
		}
		id = task.ID
	}
	if id == "" {
		return tasks, true
	}
	if deep {
		return withDescendants(tasks, id), true
	}
	return childrenByParent(tasks)[id], true
}

func stateText(state string) string { return paint(stateColors[state], state) }

func printTasks(tasks []Task, states map[string]string) {
	t := newTable("ID", "", "TITLE", "STATE", "PROGRESS", "DAYS", "DATES", "COST")
	for _, task := range tasks {
		cost := "–"
		if !task.isMasked() {
			cost = formatMoney(task.plannedCost(), task.Currency)
		}
		t.add(paint(colorCyan, task.Ref()), task.icon(), shorten(task.DisplayTitle(), 44), stateText(states[task.ID]),
			fmt.Sprintf("%3.0f%%", task.Progress), fmt.Sprintf("%.0f", task.DurationDays), task.dates(), cost)
	}
	t.print()
}

func handleCat(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 {
		usage("cat <@task>")
		return
	}
	task, tasks, ok := activeTask(cfg, pctx, args[0])
	if !ok {
		return
	}
	byID, states := indexTasks(tasks), taskStates(tasks)
	line := func(label, text string) { fmt.Printf("  %-13s %s\n", label, text) }
	heading(task.DisplayTitle(), "@"+task.ID)
	line("Type", task.Type)
	line("State", stateText(states[task.ID]))
	line("Progress", fmt.Sprintf("%s %.0f%%", progressBar(task.Progress), task.Progress))
	line("Duration", fmt.Sprintf("%.0f days", task.DurationDays))
	line("Dates", task.dates())
	if planned := firstNonEmpty(dayText(task.StartPlanned), "?") + " → " + firstNonEmpty(dayText(task.FinishPlanned), "?"); task.StartPlanned != "" && planned != task.dates() {
		line("Planned", planned)
	}
	if !task.isMasked() {
		line("Planned cost", formatMoney(task.plannedCost(), task.Currency))
		line("Actual cost", formatMoney(task.actualCost(), task.Currency))
	}
	if task.RevisionCount > 0 {
		line("Reopened", fmt.Sprintf("%d times", task.RevisionCount))
	}
	if parent, ok := byID[task.ParentID]; ok {
		line("Inside", parent.Ref()+" "+parent.DisplayTitle())
	}
	if len(task.Assignees) > 0 {
		line("Assignees", nameList(task.Assignees, memberNames(cfg, pctx.ActiveSpace.TenantID)))
	}
	for _, id := range task.Predecessors {
		if predecessor, ok := byID[id]; ok {
			line("Waits for", fmt.Sprintf("%s %s (%s)", predecessor.Ref(), predecessor.DisplayTitle(), stateText(states[id])))
		}
	}
	if task.Description != "" {
		fmt.Printf("\n  %s\n", strings.ReplaceAll(task.Description, "\n", "\n  "))
	}
	fmt.Println()
}

// ─── CREATING ───────────────────────────────────────────────────────────────

func createTask(cfg Config, pctx *PathContext, fields map[string]any) (id string, err error) {
	fields["tenant_id"], fields["space_id"] = pctx.ActiveSpace.TenantID, pctx.ActiveSpace.ID
	if _, given := fields["parent_id"]; !given && pctx.ActiveParent != nil {
		fields["parent_id"] = pctx.ActiveParent.ID
	}
	data, err := makeRequest(cfg, http.MethodPost, "/api/containers", fields)
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		return "", err
	}
	return created.ID, nil
}

const touchUsage = `touch "Title" [-d <days>] [-s <YYYY-MM-DD>] [-c <cost>] [-cur <EUR>]`

func handleTouch(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		usage(touchUsage)
		return
	}
	if _, ok := activeSpace(pctx); !ok {
		return
	}
	fields := map[string]any{"title": args[0], "type": "task", "duration_days": 1, "progress": 0}
	for i := 1; i < len(args); i += 2 {
		option := slices.IndexFunc(touchOptions, func(o taskOption) bool { return slices.Contains(o.names, args[i]) })
		if option < 0 || i+1 >= len(args) {
			usage(touchUsage)
			return
		}
		value, err := touchOptions[option].read(args[i+1])
		if err != nil {
			fail("%s: %v", args[i], err)
			return
		}
		fields[touchOptions[option].field] = value
	}
	if cost, ok := fields["cost_planned"]; ok {
		fields["item_cost_planned"] = cost // the rest of the cost would be hours of assignees
	}
	if start, ok := fields["start_date_planned"].(string); ok {
		fields["finish_date_planned"] = addDays(start, fields["duration_days"].(int))
	}
	id, err := createTask(cfg, pctx, fields)
	if err != nil {
		fail("Creating the task: %v", err)
		return
	}
	done("Created task %q (@%s)", args[0], shortID(id))
}

type taskOption struct {
	names []string
	field string
	read  func(string) (any, error)
}

var touchOptions = []taskOption{
	{[]string{"-d", "--duration"}, "duration_days", readWhole},
	{[]string{"-s", "--start"}, "start_date_planned", readDateOption},
	{[]string{"-c", "--cost"}, "cost_planned", readAmount},
	{[]string{"-cur", "--currency"}, "currency", readText},
}

func handleMkdir(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		usage(`mkdir "Title" [-g (timeline) | -m (milestone)]`)
		return
	}
	if _, ok := activeSpace(pctx); !ok {
		return
	}
	kind, name := "kanban", "board"
	if hasFlag(args, "-g", "--gantt") {
		kind, name = "gantt", "timeline"
	} else if hasFlag(args, "-m", "--milestone") {
		kind, name = "milestone", "milestone"
	}
	id, err := createTask(cfg, pctx, map[string]any{"title": args[0], "type": kind, "duration_days": 0, "progress": 0})
	if err != nil {
		fail("Creating the %s: %v", name, err)
		return
	}
	done("Created %s %q (@%s)", name, args[0], shortID(id))
}

func handleCp(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 {
		usage(`cp <@task> ["New title"]`)
		return
	}
	task, _, ok := activeTask(cfg, pctx, args[0])
	if !ok {
		return
	}
	if task.isMasked() {
		fail("You may not see everything about %q, so it cannot be copied.", task.DisplayTitle())
		return
	}
	title := task.DisplayTitle() + " (Copy)"
	if len(args) > 1 {
		title = args[1]
	}
	fields := map[string]any{
		"title": title, "type": task.Type, "description": task.Description, "progress": 0, "duration_days": int(task.DurationDays),
		"cost_planned": task.plannedCost(), "item_cost_planned": task.ItemCostPlanned, "man_cost_planned": task.ManCostPlanned,
		"cost_distribution": task.CostDistribution, "currency": task.Currency, "assignees": append([]string{}, task.Assignees...),
	}
	for field, value := range map[string]string{"parent_id": task.ParentID, "start_date_planned": task.StartPlanned, "finish_date_planned": task.FinishPlanned} {
		if value != "" {
			fields[field] = value
		} else if field == "parent_id" {
			fields[field] = nil
		}
	}
	id, err := createTask(cfg, pctx, fields)
	if err != nil {
		fail("Copying the task: %v", err)
		return
	}
	done("Copied %s to %q (@%s)", task.Ref(), title, shortID(id))
}

// ─── CHANGING ───────────────────────────────────────────────────────────────

func handleMv(cfg Config, pctx *PathContext, args []string) {
	if len(args) != 2 {
		usage(`mv <@task> <@container | / | "New title">`)
		return
	}
	task, tasks, ok := activeTask(cfg, pctx, args[0])
	if !ok {
		return
	}
	target := args[1]
	if target != "/" && !strings.HasPrefix(target, "@") {
		if err := updateTask(cfg, task.ID, map[string]any{"title": target}); err != nil {
			fail("Renaming the task: %v", err)
			return
		}
		done("Renamed %s to %q", task.Ref(), target)
		return
	}
	var parentID any
	place := "the top of the workspace"
	if target != "/" {
		parent, err := findTask(target, tasks)
		if err != nil {
			fail("%v", err)
			return
		}
		parentID, place = parent.ID, fmt.Sprintf("%q", parent.DisplayTitle())
	}
	if _, err := makeRequest(cfg, http.MethodPost, "/api/containers/"+url.PathEscape(task.ID)+"/reparent", map[string]any{"new_parent_id": parentID}); err != nil {
		fail("Moving the task: %v", err)
		return
	}
	done("Moved %q to %s", task.DisplayTitle(), place)
}

func handleRm(cfg Config, pctx *PathContext, args []string) {
	isRecursive := hasFlag(args, "-r", "-rf", "-R")
	refs := slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return strings.HasPrefix(arg, "-") })
	if len(refs) == 0 {
		usage("rm [-r] <@task> [@task...]")
		return
	}
	forEachTask(cfg, pctx, refs, func(task Task, tasks []Task) error {
		if inside := len(withDescendants(tasks, task.ID)) - 1; inside > 0 && !isRecursive {
			return fmt.Errorf("%d item(s) inside would be deleted as well, use `rm -r`", inside)
		}
		if _, err := makeRequest(cfg, http.MethodDelete, "/api/containers/"+url.PathEscape(task.ID), nil); err != nil {
			return err
		}
		done("Deleted %q (%s)", task.DisplayTitle(), task.Ref())
		return nil
	})
}

// forEachTask looks up all references before it changes the first task.
func forEachTask(cfg Config, pctx *PathContext, refs []string, change func(task Task, tasks []Task) error) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	var chosen []Task
	for _, ref := range refs {
		task, err := findTask(ref, tasks)
		if err != nil {
			fail("%v", err)
			return
		}
		chosen = append(chosen, task)
	}
	for _, task := range chosen {
		if err := change(task, tasks); err != nil {
			fail("%s: %v", task.DisplayTitle(), err)
		}
	}
}

func handleLn(cfg Config, pctx *PathContext, args []string) {
	remove := hasFlag(args, "-d", "--delete")
	refs := slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return strings.HasPrefix(arg, "-") })
	if len(refs) != 2 {
		usage("ln [-d] <@task to finish first> <@task that waits for it>")
		return
	}
	first, tasks, ok := activeTask(cfg, pctx, refs[0])
	if !ok {
		return
	}
	next, err := findTask(refs[1], tasks)
	if err != nil {
		fail("%v", err)
		return
	}
	predecessors := slices.DeleteFunc(append([]string{}, next.Predecessors...), func(id string) bool { return id == first.ID })
	if !remove {
		predecessors = append(predecessors, first.ID)
	}
	if err := updateTask(cfg, next.ID, map[string]any{"predecessors": predecessors}); err != nil {
		fail("Changing the dependency: %v", err)
		return
	}
	if remove {
		done("%q no longer waits for %q", next.DisplayTitle(), first.DisplayTitle())
	} else {
		done("%q now waits for %q", next.DisplayTitle(), first.DisplayTitle())
	}
}

func setProgress(cfg Config, pctx *PathContext, percent int, refs []string) {
	forEachTask(cfg, pctx, refs, func(task Task, _ []Task) error {
		if task.isBoard() {
			return fmt.Errorf("the progress of a board follows from its tasks")
		}
		if err := updateTask(cfg, task.ID, map[string]any{"progress": percent}); err != nil {
			return err
		}
		done("%s %s %d%%", task.DisplayTitle(), progressBar(float64(percent)), percent)
		return nil
	})
}

func handleDone(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 {
		usage("done <@task> [@task...]")
		return
	}
	setProgress(cfg, pctx, 100, args)
}

func handleChmod(cfg Config, pctx *PathContext, args []string) {
	if len(args) < 2 {
		usage("chmod <0-100> <@task> [@task...]")
		return
	}
	percent, err := readPercent(strings.TrimPrefix(args[0], "+"))
	if err != nil {
		fail("%v", err)
		return
	}
	setProgress(cfg, pctx, percent.(int), args[1:])
}

// setFields are the names `set` knows and the fields of the API they stand for.
var setFields = []taskOption{
	{[]string{"progress"}, "progress", readPercent},
	{[]string{"days"}, "duration_days", readWhole},
	{[]string{"offset"}, "offset_days", readWhole},
	{[]string{"start"}, "start_date_planned", readDateOption},
	{[]string{"finish"}, "finish_date_planned", readDateOption},
	{[]string{"planned"}, "cost_planned", readAmount},
	{[]string{"actual"}, "cost_actual", readAmount},
	{[]string{"currency"}, "currency", readText},
	{[]string{"distribution"}, "cost_distribution", readDistribution},
}

func readDistribution(text string) (any, error) {
	if !slices.Contains([]string{"linear", "on_start", "on_finish"}, text) {
		return nil, fmt.Errorf("%q is not linear, on_start or on_finish", text)
	}
	return text, nil
}

const setUsage = `set <@task> [progress=50] [days=5] [offset=2] [start=2027-03-01] [finish=2027-03-06] [planned=1200] [actual=900] [currency=EUR] [distribution=linear|on_start|on_finish]`

func handleSet(cfg Config, pctx *PathContext, args []string) {
	if len(args) < 2 {
		usage(setUsage)
		return
	}
	changes := map[string]any{}
	for _, arg := range args[1:] {
		name, text, _ := strings.Cut(arg, "=")
		field := slices.IndexFunc(setFields, func(o taskOption) bool { return o.names[0] == name })
		if field < 0 {
			usage(setUsage)
			return
		}
		value, err := setFields[field].read(text)
		if err != nil {
			fail("%s: %v", name, err)
			return
		}
		changes[setFields[field].field] = value
	}
	task, tasks, ok := activeTask(cfg, pctx, args[0])
	if !ok {
		return
	}
	if err := completeChanges(task, changes); err != nil {
		fail("%v", err)
		return
	}
	if len(childrenByParent(tasks)[task.ID]) > 0 && (changes["cost_planned"] != nil || changes["cost_actual"] != nil) {
		fail("The costs of %q are the sum of what is inside it.", task.DisplayTitle())
		return
	}
	if err := updateTask(cfg, task.ID, changes); err != nil {
		fail("Saving the task: %v", err)
		return
	}
	// The API leaves out costs that a person may not change, without an error
	saved, _, ok := activeTask(cfg, pctx, task.ID)
	if !ok {
		return
	}
	if isOther(changes["cost_planned"], saved.plannedCost()) || isOther(changes["cost_actual"], saved.actualCost()) {
		fail("The costs were not saved: only admins may change them.")
		return
	}
	done("Saved %q", task.DisplayTitle())
}

func isOther(sent any, saved float64) bool {
	amount, wasSent := sent.(float64)
	return wasSent && math.Abs(amount-saved) >= 0.01
}

// completeChanges adds the fields that belong together: a cost is material plus work, and start,
// finish and duration have to fit.
func completeChanges(task Task, changes map[string]any) error {
	for _, cost := range []struct {
		total, item string
		work        float64
	}{{"cost_planned", "item_cost_planned", task.ManCostPlanned}, {"cost_actual", "item_cost_actual", task.ManCostActual}} {
		total, isSet := changes[cost.total].(float64)
		if !isSet {
			continue
		}
		if total < cost.work {
			return fmt.Errorf("the work alone costs %s, so the total cannot be lower", formatMoney(cost.work, task.Currency))
		}
		changes[cost.item] = total - cost.work
	}

	newStart, hasStart := changes["start_date_planned"].(string)
	newFinish, hasFinish := changes["finish_date_planned"].(string)
	days, hasDays := changes["duration_days"].(int)
	if !hasDays {
		days = int(task.DurationDays)
	}
	switch {
	case hasFinish:
		start, ok := readDay(firstNonEmpty(newStart, task.StartPlanned))
		finish, _ := readDay(newFinish)
		if hasDays && !hasStart {
			changes["start_date_planned"] = storedDay(finish - days)
			return nil
		}
		if !ok {
			return nil
		}
		if finish < start {
			return fmt.Errorf("the finish %s is before the start %s", formatDay(finish), formatDay(start))
		}
		if hasDays && days != finish-start {
			return fmt.Errorf("start, finish and days do not fit together")
		}
		changes["duration_days"] = finish - start
	case hasStart:
		changes["finish_date_planned"] = addDays(newStart, days)
	case hasDays && task.StartPlanned != "":
		changes["finish_date_planned"] = addDays(task.StartPlanned, days)
	}
	return nil
}

func handleShift(cfg Config, pctx *PathContext, args []string) {
	if len(args) < 2 {
		usage("shift <+Nd | -Nd> <@task> [@task...]")
		return
	}
	days, err := strconv.Atoi(strings.TrimSuffix(args[0], "d"))
	if err != nil || days == 0 {
		fail("%q is not a number of days like +7d or -3d", args[0])
		return
	}
	forEachTask(cfg, pctx, args[1:], func(task Task, _ []Task) error {
		changes := map[string]any{}
		for field, date := range map[string]string{"start_date_planned": task.StartPlanned, "finish_date_planned": task.FinishPlanned} {
			if date != "" {
				changes[field] = addDays(date, days)
			}
		}
		if len(changes) == 0 {
			return fmt.Errorf("it has no planned dates")
		}
		if err := updateTask(cfg, task.ID, changes); err != nil {
			return err
		}
		done("Moved %q by %+d days", task.DisplayTitle(), days)
		return nil
	})
}

func handleBulk(cfg Config, pctx *PathContext, args []string) {
	if len(args) >= 2 {
		switch args[0] {
		case "done":
			setProgress(cfg, pctx, 100, args[1:])
			return
		case "reopen":
			setProgress(cfg, pctx, 0, args[1:])
			return
		case "rm", "delete":
			handleRm(cfg, pctx, args[1:])
			return
		}
	}
	usage("bulk <done|reopen|rm> <@task> [@task...]")
}

// handleEcho reads: echo "note" >> @task
func handleEcho(cfg Config, pctx *PathContext, input string) {
	note, ref, _ := strings.Cut(strings.TrimPrefix(input, "echo "), ">>")
	handleNote(cfg, pctx, []string{ref, strings.Trim(strings.TrimSpace(note), `"'`)})
}

func handleNote(cfg Config, pctx *PathContext, args []string) {
	if len(args) != 2 || strings.TrimSpace(args[0]) == "" || args[1] == "" {
		usage(`note <@task> "Text"   or in the shell:   echo "Text" >> <@task>`)
		return
	}
	ref, note := args[0], args[1]
	task, _, ok := activeTask(cfg, pctx, ref)
	if !ok {
		return
	}
	if task.isMasked() {
		fail("You may not see the notes of %q.", task.DisplayTitle())
		return
	}
	text := note
	if task.Description != "" {
		text = task.Description + "\n" + note
	}
	if err := updateTask(cfg, task.ID, map[string]any{"description": text}); err != nil {
		fail("Saving the note: %v", err)
		return
	}
	done("Added the note to %q", task.DisplayTitle())
}

// ─── SEARCHING ──────────────────────────────────────────────────────────────

func handleGrep(cfg Config, pctx *PathContext, args []string) {
	query := strings.ToLower(strings.Join(args, " "))
	if query == "" {
		usage("grep <text>")
		return
	}
	printMatches(cfg, pctx, func(task Task, _ string) bool {
		return strings.Contains(strings.ToLower(task.Title+"\n"+task.Description), query) || strings.HasPrefix(task.ID, query)
	})
}

func handleFind(cfg Config, pctx *PathContext, args []string) {
	kind, today := "", dayOf(time.Now())
	for i, arg := range args {
		if arg == "-type" && i+1 < len(args) {
			kind = args[i+1]
		} else if strings.HasPrefix(arg, "-") && !slices.Contains([]string{"-type", "-overdue", "-done", "-todo", "-blocked"}, arg) {
			usage("find [-type <task|milestone|kanban|gantt>] [-overdue] [-blocked] [-done] [-todo]")
			return
		}
	}
	printMatches(cfg, pctx, func(task Task, state string) bool {
		return (kind == "" || task.Type == kind) &&
			(!hasFlag(args, "-overdue") || isOverdue(task, today)) &&
			(!hasFlag(args, "-done") || state == stateDone) &&
			(!hasFlag(args, "-todo") || task.Progress == 0) &&
			(!hasFlag(args, "-blocked") || state == stateBlocked)
	})
}

func printMatches(cfg Config, pctx *PathContext, matches func(task Task, state string) bool) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	states := taskStates(tasks)
	var found []Task
	for _, task := range tasks {
		if matches(task, states[task.ID]) {
			found = append(found, task)
		}
	}
	if len(found) == 0 {
		fmt.Println("Nothing matches.")
		return
	}
	printTasks(found, states)
}

// handleHeadTail shows the first tasks, or the last ones.
func handleHeadTail(cfg Config, pctx *PathContext, args []string, fromEnd bool) {
	count := 5
	if len(args) > 0 {
		number, err := strconv.Atoi(strings.TrimPrefix(args[len(args)-1], "-"))
		if err != nil || number < 1 {
			usage("head|tail [-n <count>]")
			return
		}
		count = number
	}
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	states := taskStates(tasks)
	count = min(count, len(tasks))
	if fromEnd {
		tasks = tasks[len(tasks)-count:]
	}
	printTasks(tasks[:count], states)
}

func handleWc(cfg Config, pctx *PathContext) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	var days, cost float64
	finished, work := 0, costTasks(tasks)
	for _, task := range work {
		days += task.DurationDays
		cost += task.plannedCost()
		if task.isDone() {
			finished++
		}
	}
	fmt.Printf("  Tasks:   %d (%d done, %d open)\n", len(work), finished, len(work)-finished)
	fmt.Printf("  Days:    %.0f\n", days)
	fmt.Printf("  Budget:  %s\n", formatMoney(cost, mainCurrency(tasks)))
}
