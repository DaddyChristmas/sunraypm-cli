// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// handleDispatch prints the open tasks that have to be done for a task, in the order to do them, as
// a sheet to sign.
func handleDispatch(cfg Config, pctx *PathContext, args []string) {
	if len(args) == 0 {
		usage("dispatch <@task>")
		return
	}
	target, tasks, ok := activeTask(cfg, pctx, args[0])
	if !ok {
		return
	}
	targetTask, critical := &target, criticalIDs(tasks)

	taskMap := indexTasks(tasks)

	ancestors := make(map[string]bool)
	queue := []string{targetTask.ID}
	visited := map[string]bool{targetTask.ID: true}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if t, ok := taskMap[curr]; ok {
			for _, predID := range t.Predecessors {
				if !visited[predID] {
					visited[predID] = true
					ancestors[predID] = true
					queue = append(queue, predID)
				}
			}
		}
	}

	var relevant []Task
	for _, t := range tasks { // in the order of the list, so that the sheet is always the same
		if ancestors[t.ID] && !t.isDone() {
			relevant = append(relevant, t)
		}
	}
	relevant = append(relevant, *targetTask)

	relSet := make(map[string]bool)
	inDeg := make(map[string]int)
	adj := make(map[string][]string)
	for _, r := range relevant {
		relSet[r.ID] = true
		inDeg[r.ID] = 0
		adj[r.ID] = []string{}
	}
	for _, r := range relevant {
		for _, pid := range r.Predecessors {
			if relSet[pid] {
				adj[pid] = append(adj[pid], r.ID)
				inDeg[r.ID]++
			}
		}
	}

	var topoQ []string
	for _, r := range relevant {
		if inDeg[r.ID] == 0 {
			topoQ = append(topoQ, r.ID)
		}
	}

	var chain []Task
	for len(topoQ) > 0 {
		currID := topoQ[0]
		topoQ = topoQ[1:]
		if t, ok := taskMap[currID]; ok {
			chain = append(chain, t)
		}
		for _, neighbor := range adj[currID] {
			inDeg[neighbor]--
			if inDeg[neighbor] == 0 {
				topoQ = append(topoQ, neighbor)
			}
		}
	}

	var finalChain []Task
	for _, c := range chain {
		if c.ID != targetTask.ID {
			finalChain = append(finalChain, c)
		}
	}
	finalChain = append(finalChain, *targetTask)

	earliestStart := ""
	latestFinish := ""
	totalDays := 0.0
	for _, c := range finalChain {
		s := dayText(c.Start)
		f := dayText(c.Finish)
		totalDays += c.DurationDays
		if s != "" && (earliestStart == "" || s < earliestStart) {
			earliestStart = s
		}
		if f != "" && (latestFinish == "" || f > latestFinish) {
			latestFinish = f
		}
	}

	div := strings.Repeat("=", 80)
	subDiv := strings.Repeat("-", 80)

	// Compute DAG depth for multi-level tree
	chainIDSet := make(map[string]bool)
	for _, c := range finalChain {
		chainIDSet[c.ID] = true
	}
	depthMap := make(map[string]int)
	for _, task := range finalChain {
		maxPredDepth := -1
		for _, pid := range task.Predecessors {
			if chainIDSet[pid] {
				d := depthMap[pid]
				if d > maxPredDepth {
					maxPredDepth = d
				}
			}
		}
		if maxPredDepth == -1 {
			depthMap[task.ID] = 0
		} else {
			depthMap[task.ID] = maxPredDepth + 1
		}
	}

	depths := make([]int, len(finalChain))
	for i, task := range finalChain {
		depths[i] = depthMap[task.ID]
	}

	fmt.Println()
	fmt.Println(div)
	fmt.Printf("                   SUNRAYPM OPERATIONAL DISPATCH SHEET\n")
	fmt.Printf("                DETERMINISTIC TASK CHAIN & VERIFICATION\n")
	fmt.Println(div)
	orgName, spaceName := firstNonEmpty(pctx.ActiveSpace.TenantName, "Workspace"), pctx.ActiveSpace.Name
	fmt.Printf("  ORGANIZATION: %-24s SPACE:       %s\n", strings.ToUpper(orgName), strings.ToUpper(spaceName))
	fmt.Printf("  DISPATCH ID : DSP-%-20s GENERATED:   %s UTC\n", targetTask.ID[:min(8, len(targetTask.ID))], time.Now().UTC().Format("2006-01-02 15:04"))
	fmt.Printf("  TARGET TASK : %-24s HORIZON:     [%s] ──▶ [%s] (%.0fd)\n", targetTask.DisplayTitle(), earliestStart, latestFinish, totalDays)
	fmt.Println(div)

	fmt.Println("DEPENDENCY GRAPH (EXECUTION ORDER):")
	for idx, item := range finalChain {
		d := depths[idx]
		isTarget := item.ID == targetTask.ID
		seq := fmt.Sprintf("%02d", idx+1)
		title := item.DisplayTitle()
		progress := int(math.Round(item.Progress))

		prefix := ""
		if d == 0 {
			if idx == 0 {
				if len(finalChain) == 1 {
					prefix = "─── "
				} else {
					prefix = "┌── "
				}
			} else {
				hasLaterRoot := false
				for j := idx + 1; j < len(depths); j++ {
					if depths[j] == 0 {
						hasLaterRoot = true
						break
					}
				}
				if hasLaterRoot {
					prefix = "├── "
				} else {
					prefix = "└── "
				}
			}
		} else {
			cols := ""
			for k := 0; k < d; k++ {
				if k == d-1 {
					hasLaterSibling := false
					for j := idx + 1; j < len(depths); j++ {
						if depths[j] < d {
							break
						}
						if depths[j] == d {
							hasLaterSibling = true
							break
						}
					}
					if hasLaterSibling {
						cols += "├──► "
					} else {
						cols += "└──► "
					}
				} else {
					colActive := false
					for j := idx + 1; j < len(depths); j++ {
						if depths[j] <= k {
							colActive = true
							break
						}
					}
					if colActive {
						cols += "│    "
					} else {
						cols += "     "
					}
				}
			}
			prefix = cols
		}

		targetTag := ""
		if isTarget {
			targetTag = " [TARGET DESTINATION]"
		}
		critTag := ""
		if critical[item.ID] {
			critTag = " [CRITICAL]"
		}
		fmt.Printf("  %s[%s] %s (%d%%)%s%s\n", prefix, seq, title, progress, critTag, targetTag)
	}
	fmt.Println()
	fmt.Println(div)
	fmt.Println("TASK EXECUTION CHECKLIST (TOPOLOGICAL ORDER):")
	fmt.Println(subDiv)

	for idx, item := range finalChain {
		seq := fmt.Sprintf("%02d", idx+1)
		status := fmt.Sprintf("[%3.0f%%]", item.Progress)
		if item.Progress >= 100 {
			status = "[  ✓ ]"
		}
		isTarget := item.ID == targetTask.ID
		targetBadge := ""
		if isTarget {
			targetBadge = " [TARGET DESTINATION]"
		}

		fmt.Printf("  [ ] #%s %s %s%s\n", seq, status, item.DisplayTitle(), targetBadge)
		fmt.Printf("      ID: @%s | Duration: %.0fd | %s ──▶ %s\n", item.ID[:min(8, len(item.ID))], item.DurationDays, firstNonEmpty(dayText(item.Start), "?"), firstNonEmpty(dayText(item.Finish), "?"))
		if strings.TrimSpace(item.Description) != "" {
			descLines := strings.Split(strings.TrimSpace(item.Description), "\n")
			for lIdx, dLine := range descLines {
				if lIdx == 0 {
					fmt.Printf("      Notes: %s\n", dLine)
				} else {
					fmt.Printf("             %s\n", dLine)
				}
			}
		}
		fmt.Println(subDiv)
	}

	fmt.Println()
	fmt.Println("DISPATCHED BY: _____________________    EXECUTED BY: _____________________")
	fmt.Println("SIGNATURE:     _____________________    SIGNATURE:   _____________________")
	fmt.Println("DATE / TIME:   _____________________    VERIFIED BY: _____________________")
	fmt.Println(div)
	fmt.Println()
}
