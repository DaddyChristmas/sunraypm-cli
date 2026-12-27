// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// idList reads ids that arrive as an array or, from some routes, as a string with one in it.
type idList []string

func (l *idList) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) == nil {
		data = []byte(text)
	}
	var ids []string
	_ = json.Unmarshal(data, &ids) // anything else counts as no ids
	*l = ids
	return nil
}

type taskProperties struct {
	SprintID string
}

func (p *taskProperties) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) == nil {
		data = []byte(text)
	}
	var values map[string]any
	_ = json.Unmarshal(data, &values)
	p.SprintID, _ = values["sprint_id"].(string)
	return nil
}

type Task struct {
	ID               string         `json:"id"`
	ParentID         string         `json:"parent_id"`
	Type             string         `json:"type"`
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	AccessLevel      string         `json:"access_level"` // "metadata": only dates and title are known
	Progress         float64        `json:"progress"`
	RevisionCount    int            `json:"revision_count"` // times it was reopened
	DurationDays     float64        `json:"duration_days"`
	OffsetDays       float64        `json:"offset_days"`
	LevelingDelay    float64        `json:"leveling_delay"`
	StartPlanned     string         `json:"start_date_planned"`
	FinishPlanned    string         `json:"finish_date_planned"`
	StartEstimated   string         `json:"start_date_estimated"`
	FinishEstimated  string         `json:"finish_date_estimated"`
	StartActual      string         `json:"start_date_actual"`
	FinishActual     string         `json:"finish_date_actual"`
	Currency         string         `json:"currency"`
	CostPlanned      float64        `json:"cost_planned"`
	CostActual       float64        `json:"cost_actual"`
	ItemCostPlanned  float64        `json:"item_cost_planned"`
	ItemCostActual   float64        `json:"item_cost_actual"`
	ManCostPlanned   float64        `json:"man_cost_planned"`
	ManCostActual    float64        `json:"man_cost_actual"`
	CostDistribution string         `json:"cost_distribution"`
	Assignees        idList         `json:"assignees"`
	Predecessors     idList         `json:"predecessors"`
	Properties       taskProperties `json:"properties"`

	// Start and Finish are the dates that count: actual before estimated before planned
	Start  string `json:"-"`
	Finish string `json:"-"`
}

// DisplayTitle is the title on one line.
func (t Task) DisplayTitle() string {
	return firstNonEmpty(strings.Join(strings.Fields(t.Title), " "), "Untitled")
}

func (t Task) Ref() string       { return "@" + shortID(t.ID) }
func (t Task) isDone() bool      { return t.Progress >= 100 }
func (t Task) isMasked() bool    { return t.AccessLevel == "metadata" }
func (t Task) isMilestone() bool { return t.Type == "milestone" }

// isBoard is true for what only groups tasks and has no dates or costs of its own.
func (t Task) isBoard() bool { return t.Type == "kanban" || t.Type == "gantt" }

func (t Task) isContainer() bool { return t.Type != "task" && t.Type != "milestone" }

func (t Task) icon() string {
	switch {
	case t.isMilestone():
		return "[M]"
	case t.isContainer():
		return "[C]"
	}
	return "[T]"
}

func (t Task) dates() string {
	if t.Start == "" && t.Finish == "" {
		return "-"
	}
	return firstNonEmpty(dayText(t.Start), "?") + " → " + firstNonEmpty(dayText(t.Finish), "?")
}

// plannedCost and actualCost include work and material. The total is missing in some older tasks.
func (t Task) plannedCost() float64 {
	if t.CostPlanned != 0 {
		return t.CostPlanned
	}
	return t.ItemCostPlanned + t.ManCostPlanned
}

func (t Task) actualCost() float64 {
	if t.CostActual != 0 {
		return t.CostActual
	}
	return t.ItemCostActual + t.ManCostActual
}

// ─── DAYS ───────────────────────────────────────────────────────────────────

const dayLayout = "2006-01-02"

// dayText is the day of a stored date. Task dates are days: the time in them means nothing.
func dayText(date string) string { return date[:min(len(dayLayout), len(date))] }

// readDay returns the days since 1970 of a stored date.
func readDay(date string) (int, bool) {
	day, err := time.Parse(dayLayout, dayText(date))
	if err != nil {
		return 0, false
	}
	return int(day.Unix() / 86400), true
}

// dayOf returns the days since 1970 of a moment, in local time.
func dayOf(moment time.Time) int {
	year, month, day := moment.Date()
	return int(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func formatDay(day int) string { return time.Unix(int64(day)*86400, 0).UTC().Format(dayLayout) }

// storedDay is a day as the web app stores it.
func storedDay(day int) string { return formatDay(day) + "T12:00:00Z" }

func addDays(date string, days int) string {
	if day, ok := readDay(date); ok {
		return storedDay(day + days)
	}
	return date
}

// withEffectiveDates fills Start and Finish. The API keeps the days a leveled task has to wait
// apart, so they are added to the forecast here.
func withEffectiveDates(tasks []Task, isLeveled bool) []Task {
	for i := range tasks {
		task := &tasks[i]
		if wait := int(task.LevelingDelay); isLeveled && wait > 0 && task.StartActual == "" {
			task.StartEstimated, task.FinishEstimated = addDays(task.StartEstimated, wait), addDays(task.FinishEstimated, wait)
		}
		task.Start = firstNonEmpty(task.StartActual, task.StartEstimated, task.StartPlanned)
		task.Finish = firstNonEmpty(task.FinishActual, task.FinishEstimated, task.FinishPlanned)
	}
	return tasks
}

// ─── STATE ──────────────────────────────────────────────────────────────────

const (
	stateTodo       = "to do"
	stateInProgress = "in progress"
	stateBlocked    = "blocked"
	stateDone       = "done"
)

var stateColors = map[string]string{
	stateTodo: colorGray, stateInProgress: colorYellow, stateBlocked: colorRed, stateDone: colorGreen,
}

func indexTasks(tasks []Task) map[string]Task {
	byID := make(map[string]Task, len(tasks))
	for _, task := range tasks {
		byID[task.ID] = task
	}
	return byID
}

func childrenByParent(tasks []Task) map[string][]Task {
	children := map[string][]Task{}
	for _, task := range tasks {
		if task.ParentID != "" {
			children[task.ParentID] = append(children[task.ParentID], task)
		}
	}
	return children
}

// taskStates works out the state of every task by the rules of the web app. A container is blocked
// as soon as something inside it is.
func taskStates(tasks []Task) map[string]string {
	byID, children := indexTasks(tasks), childrenByParent(tasks)
	var isBlocked func(task Task, seen map[string]bool) bool
	isBlocked = func(task Task, seen map[string]bool) bool {
		if task.isDone() || seen[task.ID] {
			return false
		}
		seen[task.ID] = true // ends loops in old data
		if len(openPredecessors(task, byID)) > 0 {
			return true
		}
		return task.isContainer() && slices.ContainsFunc(children[task.ID], func(child Task) bool { return isBlocked(child, seen) })
	}
	states := make(map[string]string, len(tasks))
	for _, task := range tasks {
		switch {
		case task.isDone():
			states[task.ID] = stateDone
		case isBlocked(task, map[string]bool{}):
			states[task.ID] = stateBlocked
		case task.Progress > 0:
			states[task.ID] = stateInProgress
		default:
			states[task.ID] = stateTodo
		}
	}
	return states
}

// openPredecessors are the unfinished tasks this one waits for. Ones that are not visible are left out.
func openPredecessors(task Task, byID map[string]Task) []Task {
	var open []Task
	for _, id := range task.Predecessors {
		if predecessor, ok := byID[id]; ok && !predecessor.isDone() {
			open = append(open, predecessor)
		}
	}
	return open
}

func isOverdue(task Task, today int) bool {
	finish, ok := readDay(task.Finish)
	return ok && !task.isDone() && !task.isBoard() && !task.isMasked() && finish < today
}

// costTasks are the tasks whose costs count. The API adds costs up into everything that has
// children, so only the lowest level does. The costs of masked tasks are unknown.
func costTasks(tasks []Task) []Task {
	children := childrenByParent(tasks)
	var counted []Task
	for _, task := range tasks {
		if !task.isBoard() && !task.isMasked() && len(children[task.ID]) == 0 {
			counted = append(counted, task)
		}
	}
	return counted
}

// withDescendants returns a task and everything inside it.
func withDescendants(tasks []Task, id string) []Task {
	children, inside := childrenByParent(tasks), map[string]bool{id: true}
	for queue := []string{id}; len(queue) > 0; queue = queue[1:] {
		for _, child := range children[queue[0]] {
			if !inside[child.ID] {
				inside[child.ID] = true
				queue = append(queue, child.ID)
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(tasks), func(task Task) bool { return !inside[task.ID] })
}

// ─── REFERENCES ─────────────────────────────────────────────────────────────

// findTask finds the task that "@1a2b3c4d", "@title" or a part of either stands for. When a
// reference fits several tasks it takes none of them: the next step may be to delete it.
func findTask(ref string, tasks []Task) (Task, error) {
	query := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
	if query == "" {
		return Task{}, errors.New("no task given")
	}
	title := func(task Task) string { return strings.ToLower(task.DisplayTitle()) }
	for _, fits := range []func(Task) bool{
		func(task Task) bool { return task.ID == query },
		func(task Task) bool { return title(task) == query },
		func(task Task) bool { return strings.HasPrefix(task.ID, query) },
		func(task Task) bool { return strings.Contains(title(task), query) },
	} {
		var found []Task
		for _, task := range tasks {
			if fits(task) {
				found = append(found, task)
			}
		}
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			var lines []string
			for _, task := range found[:min(8, len(found))] {
				lines = append(lines, fmt.Sprintf("  %s  %s", task.Ref(), task.DisplayTitle()))
			}
			if len(found) > len(lines) {
				lines = append(lines, "  ...")
			}
			return Task{}, fmt.Errorf("%q fits %d tasks, use the id of one of them:\n%s", ref, len(found), strings.Join(lines, "\n"))
		}
	}
	return Task{}, fmt.Errorf("no task matches %q", ref)
}

func filterTasksByQuery(query string, tasks []Task) []Task {
	clean := strings.ToLower(strings.TrimPrefix(query, "@"))
	var matches []Task
	for _, t := range tasks {
		if strings.HasPrefix(t.ID, clean) || strings.Contains(strings.ToLower(t.DisplayTitle()), clean) {
			matches = append(matches, t)
		}
	}
	return matches
}
