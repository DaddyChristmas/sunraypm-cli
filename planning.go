// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Earned value management: how much was planned, achieved and spent by a day. The rules are those
// of the web app (utils/earnedValue.js), so that both show the same figures.

const maxCurvePoints = 60

type dayRange struct{ start, finish int }

type evmTask struct {
	id           string
	planned      float64
	recorded     float64 // actual cost as entered
	progress     float64
	distribution string
	plan         *dayRange
	actualStart  *int
}

type evmProject struct {
	tasks []evmTask
	span  *dayRange // of all plans; nil when no task has dates
}

// readPlan returns the planned days. The forecast stands in for a task without planned dates.
func readPlan(task Task) *dayRange {
	for _, dates := range [][2]string{{task.StartPlanned, task.FinishPlanned}, {task.StartEstimated, task.FinishEstimated}} {
		start, hasStart := readDay(dates[0])
		finish, hasFinish := readDay(dates[1])
		if !hasStart && !hasFinish {
			continue
		}
		if !hasStart {
			start = finish - int(task.DurationDays)
		}
		if !hasFinish {
			finish = start + int(task.DurationDays)
		}
		return &dayRange{start, max(start, finish)}
	}
	return nil
}

func readProject(tasks []Task) evmProject {
	var project evmProject
	for _, task := range costTasks(tasks) {
		item := evmTask{
			id: task.ID, planned: task.plannedCost(), recorded: task.actualCost(),
			progress: min(100, max(0, task.Progress)), distribution: task.CostDistribution, plan: readPlan(task),
		}
		if day, ok := readDay(task.StartActual); ok {
			item.actualStart = &day
		}
		if item.plan != nil {
			if project.span == nil {
				project.span = &dayRange{item.plan.start, item.plan.finish}
			}
			project.span.start = min(project.span.start, item.plan.start)
			project.span.finish = max(project.span.finish, item.plan.finish)
		}
		project.tasks = append(project.tasks, item)
	}
	return project
}

// plannedShare is the share of a plan that should be reached by the end of a day.
func plannedShare(plan dayRange, distribution string, day int) float64 {
	switch {
	case distribution == "on_start":
		if day >= plan.start {
			return 1
		}
		return 0
	case day >= plan.finish:
		return 1
	case distribution == "on_finish" || day <= plan.start:
		return 0
	}
	return float64(day-plan.start) / float64(plan.finish-plan.start)
}

// plannedValue spreads work without dates evenly over the project, so that the plan still adds up
// to the budget.
func (p evmProject) plannedValue(day int) float64 {
	if p.span == nil {
		return 0
	}
	total := 0.0
	for _, task := range p.tasks {
		if task.plan == nil {
			total += task.planned * plannedShare(*p.span, "linear", day)
		} else {
			total += task.planned * plannedShare(*task.plan, task.distribution, day)
		}
	}
	return total
}

func (t evmTask) earnedValue(progress float64) float64 { return t.planned * progress / 100 }

// isEstimated: where no cost was ever recorded, it is assumed to follow the progress.
func (t evmTask) isEstimated() bool { return t.recorded == 0 && t.progress > 0 && t.planned > 0 }

func (t evmTask) actualCost(progress, recorded float64) float64 {
	switch {
	case recorded > 0 || !t.isEstimated():
		return recorded
	case t.distribution == "on_start":
		if progress > 0 {
			return t.planned
		}
		return 0
	case t.distribution == "on_finish":
		if progress == 100 {
			return t.planned
		}
		return 0
	}
	return t.earnedValue(progress)
}

func estimateAtCompletion(budget, earned, spent float64) float64 {
	if spent == 0 {
		return budget
	}
	// Money spent without any result says nothing about efficiency: the whole work is still to be paid
	estimate := spent + budget - earned
	if earned > 0 {
		estimate = budget * spent / earned
	}
	return max(spent, estimate)
}

// evmMetrics are the figures of a day. CPI and SPI are nil as long as there is nothing to compare
// with: no cost so far, or nothing planned to be done yet.
type evmMetrics struct {
	BAC              float64  `json:"BAC"`
	PV               float64  `json:"PV"`
	EV               float64  `json:"EV"`
	AC               float64  `json:"AC"`
	CV               float64  `json:"CV"`
	SV               float64  `json:"SV"`
	CPI              *float64 `json:"CPI"`
	SPI              *float64 `json:"SPI"`
	EAC              float64  `json:"EAC"`
	VAC              float64  `json:"VAC"`
	Currency         string   `json:"currency"`
	TaskCount        int      `json:"task_count"`
	EstimatedCount   int      `json:"estimated_cost_count"`
	UndatedCount     int      `json:"undated_count"`
	HasRecordedCosts bool     `json:"has_recorded_costs"`
}

func getEvmMetrics(tasks []Task, now time.Time) evmMetrics {
	project := readProject(tasks)
	m := evmMetrics{Currency: mainCurrency(tasks), PV: project.plannedValue(dayOf(now)), TaskCount: len(project.tasks)}
	for _, task := range project.tasks {
		m.BAC += task.planned
		m.EV += task.earnedValue(task.progress)
		m.AC += task.actualCost(task.progress, task.recorded)
		if task.isEstimated() {
			m.EstimatedCount++
		}
		if task.plan == nil && task.planned > 0 {
			m.UndatedCount++
		}
		m.HasRecordedCosts = m.HasRecordedCosts || task.recorded > 0
	}
	ratio := func(value, base float64) *float64 {
		if base <= 0 {
			return nil
		}
		result := value / base
		return &result
	}
	m.CV, m.SV = m.EV-m.AC, m.EV-m.PV
	m.CPI, m.SPI = ratio(m.EV, m.AC), ratio(m.EV, m.PV)
	m.EAC = estimateAtCompletion(m.BAC, m.EV, m.AC)
	m.VAC = m.BAC - m.EAC
	return m
}

// ─── HISTORY ────────────────────────────────────────────────────────────────

// progressEvent is one recorded change of a task's progress or actual cost.
type progressEvent struct {
	TaskID   string    `json:"container_id"`
	Field    string    `json:"field"`
	OldValue *float64  `json:"old_value"`
	Value    float64   `json:"value"`
	At       time.Time `json:"at"`
}

type fieldHistory map[string][]progressEvent // by "<task id>/<field>", oldest first

func groupEvents(events []progressEvent) fieldHistory {
	sorted := slices.Clone(events)
	slices.SortStableFunc(sorted, func(a, b progressEvent) int { return a.At.Compare(b.At) })
	history := fieldHistory{}
	for _, event := range sorted {
		key := event.TaskID + "/" + event.Field
		history[key] = append(history[key], event)
	}
	return history
}

// valueAt is what a field was at the end of a past day. Without a record of changes the value of
// today is all there is: it counts from the start of the work.
func (h fieldHistory) valueAt(taskID, field string, current float64, since *int, day int) float64 {
	changes := h[taskID+"/"+field]
	if len(changes) == 0 {
		if since != nil && day >= *since {
			return current
		}
		return 0
	}
	value := 0.0
	if changes[0].OldValue != nil {
		value = *changes[0].OldValue
	}
	for _, change := range changes {
		if dayOf(change.At.Local()) <= day {
			value = change.Value
		}
	}
	return value
}

type curvePoint struct {
	day        int
	PV, EV, AC float64
	isKnown    bool // EV and AC are; they end today
}

// getSCurve returns the cumulative figures over time, or nothing when no task has dates.
func getSCurve(tasks []Task, events []progressEvent, now time.Time) []curvePoint {
	project := readProject(tasks)
	if project.span == nil {
		return nil
	}
	today := dayOf(now)
	first, last := project.span.start, max(project.span.finish, today)
	if slices.ContainsFunc(project.tasks, func(t evmTask) bool { return t.progress > 0 || t.recorded > 0 }) {
		first = min(first, today)
	}

	step := max(1, int(math.Ceil(float64(last-first)/float64(maxCurvePoints-3)))) // room for both ends and today
	days := []int{last}
	for day := first; day < last; day += step {
		days = append(days, day)
	}
	if today >= first {
		days = append(days, today)
	}
	slices.Sort(days)

	history := groupEvents(events)
	var points []curvePoint
	for _, day := range slices.Compact(days) {
		point := curvePoint{day: day, PV: project.plannedValue(day), isKnown: day <= today}
		for _, task := range project.tasks {
			progress, recorded := task.progress, task.recorded
			if day < today {
				since := task.actualStart
				if since == nil && task.plan != nil {
					since = &task.plan.start
				}
				progress = history.valueAt(task.id, "progress", progress, since, day)
				recorded = history.valueAt(task.id, "cost_actual", recorded, since, day)
			}
			point.EV += task.earnedValue(progress)
			point.AC += task.actualCost(progress, recorded)
		}
		points = append(points, point)
	}
	return points
}

// ─── CRITICAL PATH ──────────────────────────────────────────────────────────

type pathNode struct {
	task                                       Task
	duration, offset                           int
	earliestStart, earliestFinish, latestStart int
	successors                                 []*pathNode
	openPredecessors                           int
}

// slack is the number of days a task can slip without moving the end of the project.
func (n *pathNode) slack() int { return n.latestStart - n.earliestStart }

// getCriticalPath works out the slack of every task (utils/criticalPath.js), the earliest one
// first. Tasks in a dependency loop have no order and are left out.
func getCriticalPath(tasks []Task) []*pathNode {
	projectStart := math.MaxInt
	for _, task := range tasks {
		if day, ok := readDay(task.Start); ok {
			projectStart = min(projectStart, day)
		}
	}
	nodes := make(map[string]*pathNode, len(tasks))
	for _, task := range tasks {
		node := &pathNode{task: task, duration: max(0, int(task.DurationDays)), offset: int(task.OffsetDays)}
		start, hasStart := readDay(task.Start)
		finish, hasFinish := readDay(task.Finish)
		if hasStart {
			node.earliestStart = start - projectStart
		}
		if task.isDone() && hasStart && hasFinish { // it took as long as it did, whatever was planned
			node.duration = max(0, finish-start)
		} else if node.duration == 0 && !task.isMilestone() { // only a milestone is a point in time
			node.duration = 1
		}
		nodes[task.ID] = node
	}
	for _, task := range tasks {
		ids := slices.Clone(task.Predecessors)
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			if predecessor := nodes[id]; predecessor != nil {
				predecessor.successors = append(predecessor.successors, nodes[task.ID])
				nodes[task.ID].openPredecessors++
			}
		}
	}

	// Forward: a task starts on its own date or its offset after the last predecessor, whichever is later
	var ordered []*pathNode
	for _, task := range tasks {
		if node := nodes[task.ID]; node.openPredecessors == 0 {
			ordered = append(ordered, node)
		}
	}
	projectFinish := 0
	for i := 0; i < len(ordered); i++ { // grows while it runs
		node := ordered[i]
		node.earliestFinish = node.earliestStart + node.duration
		projectFinish = max(projectFinish, node.earliestFinish)
		for _, next := range node.successors {
			next.earliestStart = max(next.earliestStart, node.earliestFinish+next.offset)
			if next.openPredecessors--; next.openPredecessors == 0 {
				ordered = append(ordered, next)
			}
		}
	}

	// Backward: a task has to be finished before its first successor must start
	for _, node := range slices.Backward(ordered) {
		latestFinish := projectFinish
		for _, next := range node.successors {
			if next.openPredecessors == 0 {
				latestFinish = min(latestFinish, next.latestStart-next.offset)
			}
		}
		node.latestStart = latestFinish - node.duration
	}
	slices.SortStableFunc(ordered, func(a, b *pathNode) int { return cmp.Compare(a.earliestStart, b.earliestStart) })
	return ordered
}

func criticalIDs(tasks []Task) map[string]bool {
	critical := map[string]bool{}
	for _, node := range getCriticalPath(tasks) {
		if node.slack() <= 0 {
			critical[node.task.ID] = true
		}
	}
	return critical
}
