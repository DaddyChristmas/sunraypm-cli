// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"
)

func printPreview(task Task, state string) {
	fmt.Printf("   ┌── %s\n", paint(colorGold, task.Ref()))
	fmt.Printf("   │ %s\n", paint(colorBold, task.DisplayTitle()))
	fmt.Printf("   │ %s  %s %.0f%%\n", stateText(state), progressBar(task.Progress), task.Progress)
	fmt.Printf("   │ %.0f days, %s\n", task.DurationDays, task.dates())
	if !task.isMasked() {
		fmt.Printf("   │ %s planned\n", formatMoney(task.plannedCost(), task.Currency))
	}
	fmt.Println("   └──")
}

// printOptions lists tasks to choose from. The shell needs line ends with a carriage return.
func printOptions(w io.Writer, tasks []Task, states map[string]string) {
	const most = 12
	t := newTable("REF", "", "TITLE", "PROGRESS", "STATE")
	for _, task := range tasks[:min(most, len(tasks))] {
		t.add(paint(colorCyan, task.Ref()), task.icon(), shorten(task.DisplayTitle(), 40), fmt.Sprintf("%3.0f%%", task.Progress), stateText(states[task.ID]))
	}
	var text strings.Builder
	t.write(&text)
	if len(tasks) > most {
		fmt.Fprintf(&text, "  ... and %d more\n", len(tasks)-most)
	}
	fmt.Fprint(w, strings.ReplaceAll("\n"+text.String(), "\n", "\r\n"))
}

func handleKanban(cfg Config, pctx *PathContext, query string) {
	all, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	tasks, ok := inScope(pctx, all, query, true)
	if !ok {
		return
	}
	states, columns, total := taskStates(all), map[string][]Task{}, 0
	for _, task := range tasks {
		if !task.isContainer() {
			columns[states[task.ID]] = append(columns[states[task.ID]], task)
			total++
		}
	}
	heading("Board", fmt.Sprintf("%s, %d tasks", pctx.ActiveSpace.Name, total))
	for _, state := range []string{stateTodo, stateInProgress, stateBlocked, stateDone} {
		fmt.Printf("%s\n", paint(stateColors[state], fmt.Sprintf("━━ %s (%d) %s", strings.ToUpper(state), len(columns[state]), strings.Repeat("━", 44-len(state)))))
		if len(columns[state]) > 0 {
			printCards(columns[state], indexTasks(all))
		}
		fmt.Println()
	}
}

func printCards(tasks []Task, byID map[string]Task) {
	for _, task := range tasks {
		detail := fmt.Sprintf("%.0f days, %s", task.DurationDays, task.dates())
		if !task.isDone() {
			var waiting []string
			for _, predecessor := range openPredecessors(task, byID) {
				waiting = append(waiting, predecessor.DisplayTitle())
			}
			if len(waiting) > 0 {
				detail += ", waiting for " + strings.Join(waiting, ", ")
			}
		}
		fmt.Printf("  %s  %s\n             %s %3.0f%%  %s\n", paint(colorCyan, padRight(task.Ref(), 9)), paint(colorBold, shorten(task.DisplayTitle(), 60)),
			progressBar(task.Progress), task.Progress, paint(colorGray, detail))
	}
}

const ganttWidth = 60

// handleGantt draws the tasks at their dates, all on one scale.
func handleGantt(cfg Config, pctx *PathContext, query string) {
	all, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	tasks, ok := inScope(pctx, all, query, true)
	if !ok {
		return
	}
	first, last, undated := math.MaxInt, math.MinInt, 0
	for _, task := range tasks {
		start, finish, ok := taskSpan(task)
		if !ok {
			undated++
			continue
		}
		first, last = min(first, start), max(last, finish)
	}
	heading("Timeline", pctx.ActiveSpace.Name)
	if first > last {
		fmt.Print("  No task has dates yet.\n\n")
		return
	}
	column := func(day int) int { return (day - first) * (ganttWidth - 1) / max(1, last-first) }
	today, critical := dayOf(time.Now()), criticalIDs(all)

	fmt.Printf("  %s  %s%s%s\n", padRight("", 32), formatDay(first), strings.Repeat(" ", ganttWidth-20), formatDay(last))
	for _, task := range tasks {
		start, finish, ok := taskSpan(task)
		if !ok {
			continue
		}
		cells := make([]string, ganttWidth)
		for i := range cells {
			cells[i] = " "
		}
		if today >= first && today <= last {
			cells[column(today)] = paint(colorCyan, "│")
		}
		color := colorYellow
		switch {
		case task.isDone():
			color = colorGreen
		case critical[task.ID]:
			color = colorRed
		}
		from, to := column(start), column(finish)
		filled := from + int(math.Round(float64(to-from+1)*min(100, max(0, task.Progress))/100))
		for i := from; i <= to; i++ {
			mark := "░"
			if i < filled {
				mark = "█"
			}
			cells[i] = paint(color, mark)
		}
		if task.isMilestone() {
			cells[from] = paint(color, "◆")
		}
		fmt.Printf("  %s  %s\n", padRight(paint(colorGray, task.ID[:min(6, len(task.ID))])+" "+shorten(task.DisplayTitle(), 25), 32), strings.Join(cells, ""))
	}
	fmt.Printf("\n  %s done   %s critical   %s other   ◆ milestone   %s today\n", paint(colorGreen, "█"), paint(colorRed, "█"), paint(colorYellow, "█"), paint(colorCyan, "│"))
	if undated > 0 {
		fmt.Printf("  %s\n", paint(colorGray, fmt.Sprintf("%d item(s) without dates are not shown.", undated)))
	}
	fmt.Println()
}

// taskSpan returns the days a task covers. One date is enough.
func taskSpan(task Task) (start, finish int, ok bool) {
	start, hasStart := readDay(task.Start)
	finish, hasFinish := readDay(task.Finish)
	switch {
	case !hasStart && !hasFinish:
		return 0, 0, false
	case !hasStart:
		start = finish
	case !hasFinish:
		finish = start
	}
	return start, max(start, finish), true
}

func handleTree(cfg Config, pctx *PathContext, query string) {
	all, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	tasks, ok := inScope(pctx, all, query, true)
	if !ok {
		return
	}
	// What is inside something that is not visible here is listed at the top
	byID, children := indexTasks(tasks), childrenByParent(tasks)
	var roots []Task
	for _, task := range tasks {
		if _, visible := byID[task.ParentID]; !visible {
			roots = append(roots, task)
		}
	}
	states, printed := taskStates(all), map[string]bool{}
	var show func(items []Task, indent string)
	show = func(items []Task, indent string) {
		for i, task := range items {
			if printed[task.ID] { // ends loops in old data
				continue
			}
			printed[task.ID] = true
			branch, deeper := "├── ", "│   "
			if i == len(items)-1 {
				branch, deeper = "└── ", "    "
			}
			fmt.Printf("  %s%s%s %s %s\n", indent, branch, task.icon(), paint(colorBold, task.DisplayTitle()),
				paint(stateColors[states[task.ID]], fmt.Sprintf("(%s, %.0f%%)", task.Ref(), task.Progress)))
			show(children[task.ID], indent+deeper)
		}
	}
	heading("Structure", pctx.ActiveSpace.Name)
	show(roots, "")
	fmt.Println()
}

func handleSunny(cfg Config, pctx *PathContext) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	states, count := taskStates(tasks), map[string]int{}
	for _, task := range costTasks(tasks) {
		count[states[task.ID]]++
	}
	fmt.Println()
	for i, line := range []string{`      \   /   `, `       .-.    `, `    ― ( O O ) ―`, "       `-´    ", `      /   \   `} {
		text := ""
		switch i {
		case 1:
			text = paint(colorBold, "Sunny")
		case 2:
			text = fmt.Sprintf("%d done, %d in progress, %d to do", count[stateDone], count[stateInProgress], count[stateTodo])
		case 3:
			if count[stateBlocked] > 0 {
				text = paint(colorRed, fmt.Sprintf("%d blocked", count[stateBlocked])) + ", see `find -blocked`"
			}
		}
		fmt.Printf("%s  %s\n", padRight(paint(colorGold, line), 16), text)
	}
	fmt.Println()
}
