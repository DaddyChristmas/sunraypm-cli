// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// command is one thing the program can do. The help, the manual pages and the completion of the
// shell are made from this list.
type command struct {
	names   []string // the first one is shown
	group   string
	usage   string
	summary string
	isLocal bool // needs no workspace
	run     func(cfg *Config, pctx *PathContext, args []string)
}

var commands []command

func init() { // not at the declaration, because `help` reads the list as well
	type arguments = []string
	with := func(run func(Config, *PathContext, arguments)) func(*Config, *PathContext, arguments) {
		return func(cfg *Config, pctx *PathContext, args arguments) { run(*cfg, pctx, args) }
	}
	alone := func(run func(Config, *PathContext)) func(*Config, *PathContext, arguments) {
		return func(cfg *Config, pctx *PathContext, _ arguments) { run(*cfg, pctx) }
	}
	drawing := func(run func(Config, *PathContext, string)) func(*Config, *PathContext, arguments) {
		return func(cfg *Config, pctx *PathContext, args arguments) { run(*cfg, pctx, strings.Join(args, " ")) }
	}

	commands = []command{
		{[]string{"ls", "tasks"}, "Look around", "ls [-kb | -gnt | -tree] [--json] [@container]", "List workspaces or tasks, or show them as board, timeline or tree", false, with(handleLs)},
		{[]string{"cd"}, "Look around", "cd <@workspace | @container | .. | />", "Enter a workspace, or in the shell a container", false,
			func(cfg *Config, pctx *PathContext, args arguments) { handleCd(cfg, pctx, strings.Join(args, " ")) }},
		{[]string{"pwd"}, "Look around", "pwd", "Show where you are", false, alone(func(_ Config, pctx *PathContext) { fmt.Println(pctx.Breadcrumb()) })},
		{[]string{"cat"}, "Look around", "cat <@task>", "Show everything about a task", false, with(handleCat)},
		{[]string{"kanban", "draw-kanban"}, "Look around", "kanban [@container]", "Board with to do, in progress, blocked and done", false, drawing(handleKanban)},
		{[]string{"gantt", "draw-gantt"}, "Look around", "gantt [@container]", "Timeline by date, with the critical path", false, drawing(handleGantt)},
		{[]string{"tree", "draw-tree"}, "Look around", "tree [@container]", "What is inside what", false, drawing(handleTree)},
		{[]string{"spaces"}, "Look around", "spaces [--json]", "List your workspaces", false,
			func(cfg *Config, pctx *PathContext, args arguments) {
				if len(args) > 1 && args[0] == "switch" {
					handleCd(cfg, pctx, args[1])
					return
				}
				handleSpacesList(*cfg, args)
			}},

		{[]string{"touch"}, "Change tasks", touchUsage, "Create a task", false, with(handleTouch)},
		{[]string{"mkdir"}, "Change tasks", `mkdir "Title" [-g | -m]`, "Create a board, a timeline (-g) or a milestone (-m)", false, with(handleMkdir)},
		{[]string{"set"}, "Change tasks", setUsage, "Change progress, dates or costs of a task", false, with(handleSet)},
		{[]string{"done"}, "Change tasks", "done <@task> [@task...]", "Mark tasks as done", false, with(handleDone)},
		{[]string{"chmod"}, "Change tasks", "chmod <0-100> <@task> [@task...]", "Set the progress of tasks", false, with(handleChmod)},
		{[]string{"note"}, "Change tasks", `note <@task> "Text"   or in the shell:   echo "Text" >> <@task>`, "Add a note to a task", false, with(handleNote)},
		{[]string{"mv"}, "Change tasks", `mv <@task> <@container | / | "New title">`, "Move or rename a task", false, with(handleMv)},
		{[]string{"cp"}, "Change tasks", `cp <@task> ["New title"]`, "Copy a task", false, with(handleCp)},
		{[]string{"rm"}, "Change tasks", "rm [-r] <@task> [@task...]", "Delete tasks (-r with everything inside)", false, with(handleRm)},
		{[]string{"ln", "link"}, "Change tasks", "ln [-d] <@first> <@next>", "Let a task wait for another one (-d ends it)", false, with(handleLn)},
		{[]string{"shift"}, "Change tasks", "shift <+Nd | -Nd> <@task> [@task...]", "Move the planned dates of tasks", false, with(handleShift)},
		{[]string{"bulk", "batch"}, "Change tasks", "bulk <done | reopen | rm> <@task> [@task...]", "Do the same to several tasks", false, with(handleBulk)},

		{[]string{"evm", "df"}, "Manage the project", "evm [--json]", "Earned value: BAC, PV, EV, AC, CPI, SPI, EAC and VAC", false, with(handleEVM)},
		{[]string{"scurve"}, "Manage the project", "scurve", "Planned, earned and spent value over time", false, alone(handleSCurve)},
		{[]string{"mbe", "exceptions"}, "Manage the project", "mbe [--json]   or   mbe limits [name=number...]", "What is beyond the limits: costs, dates, progress, blockers, risks", false, with(handleMBE)},
		{[]string{"cpm"}, "Manage the project", "cpm [-a]", "Critical path (-a with the slack of all tasks)", false, with(handleCPM)},
		{[]string{"sprint", "sprints"}, "Manage the project", "sprint [-a]", "Running sprints and velocity (-a with finished ones)", false, with(handleSprint)},
		{[]string{"burndown"}, "Manage the project", "burndown [sprint name]", "Work left per day of a sprint", false, with(handleBurndown)},
		{[]string{"risk", "hml", "triage"}, "Manage the project", riskUsage, "Risk register, matrix and forecast", false, with(handleRisk)},
		{[]string{"raci"}, "Manage the project", "raci <@container>", "Who is responsible for what", false, with(handleRACI)},
		{[]string{"workload", "load"}, "Manage the project", "workload", "Workload of the team, or your own", false, alone(handleWorkload)},
		{[]string{"dispatch", "ofp"}, "Manage the project", "dispatch <@task>", "Sheet with all open steps up to a task", false, with(handleDispatch)},
		{[]string{"report", "audit"}, "Manage the project", "report", "Status report as Markdown", false, alone(handleReport)},
		{[]string{"export"}, "Manage the project", "export [space | user] [--json | --md]", "Export the workspace, or everything stored about you", false, with(handleExport)},

		{[]string{"grep"}, "Search", "grep <text>", "Find tasks by title or notes", false, with(handleGrep)},
		{[]string{"find"}, "Search", "find [-type <type>] [-overdue] [-blocked] [-done] [-todo]", "Find tasks by what they are", false, with(handleFind)},
		{[]string{"head"}, "Search", "head [-n <count>]", "First tasks", false, with(func(c Config, p *PathContext, a arguments) { handleHeadTail(c, p, a, false) })},
		{[]string{"tail"}, "Search", "tail [-n <count>]", "Last tasks", false, with(func(c Config, p *PathContext, a arguments) { handleHeadTail(c, p, a, true) })},
		{[]string{"wc"}, "Search", "wc", "Number of tasks, days and budget", false, alone(handleWc)},
		{[]string{"top"}, "Search", "top", "Overview with the key figures", false, alone(func(c Config, p *PathContext) { handleSunny(c, p); handleEVM(c, p, nil) })},
		{[]string{"sunny"}, "Search", "sunny", "Say hello to Sunny", false, alone(handleSunny)},

		{[]string{"login"}, "Program", "login", "Sign in with the browser", true, func(cfg *Config, pctx *PathContext, _ arguments) { handleLogin(cfg, pctx) }},
		{[]string{"logout"}, "Program", "logout", "Sign out on this computer", true, func(cfg *Config, pctx *PathContext, _ arguments) { handleLogout(cfg, pctx) }},
		{[]string{"status", "whoami"}, "Program", "status", "Account, server and version", true, alone(handleStatus)},
		{[]string{"auth"}, "Program", "auth <login | logout | status>", "The same as the commands of that name", true,
			func(cfg *Config, pctx *PathContext, args arguments) {
				if len(args) != 1 || !slices.Contains([]string{"login", "logout", "status"}, args[0]) {
					usage("auth <login | logout | status>")
					return
				}
				runCommand(cfg, pctx, args)
			}},
		{[]string{"ping"}, "Program", "ping", "Check the connection", true, func(cfg *Config, _ *PathContext, _ arguments) { handlePing(*cfg) }},
		{[]string{"update", "upgrade"}, "Program", "update", "Install the latest version", true, func(*Config, *PathContext, arguments) { handleUpdate() }},
		{[]string{"cal"}, "Program", "cal", "Calendar of this month", true, func(*Config, *PathContext, arguments) { handleCal() }},
		{[]string{"clear"}, "Program", "clear", "Clear the screen", true, func(*Config, *PathContext, arguments) { fmt.Print("\033[H\033[2J") }},
		{[]string{"repl", "shell"}, "Program", "repl", "Start the interactive shell", true,
			func(cfg *Config, _ *PathContext, _ arguments) {
				if shellTasks == nil {
					startShell(cfg)
				}
			}},
		{[]string{"version", "--version", "-v"}, "Program", "version", "Show the version", true, func(*Config, *PathContext, arguments) { fmt.Println(AppVersion) }},
		{[]string{"help", "--help", "-h", "man"}, "Program", "help [command]", "Show this list, or how a command is used", true, func(_ *Config, _ *PathContext, args arguments) { handleHelp(args) }},
	}
}

func findCommand(name string) *command {
	name = strings.ToLower(strings.TrimPrefix(name, "/"))
	for i := range commands {
		if slices.Contains(commands[i].names, name) {
			return &commands[i]
		}
	}
	return nil
}

func handleHelp(args []string) {
	if len(args) > 0 {
		found := findCommand(args[0])
		if found == nil {
			fail("There is no command %q.", args[0])
			return
		}
		fmt.Printf("%s\n\nUsage: %s\n", found.summary, found.usage)
		if others := found.names[1:]; len(others) > 0 {
			fmt.Printf("Also:  %s\n", strings.Join(others, ", "))
		}
		return
	}
	fmt.Printf("%s %s\n", paint(colorGold+colorBold, "sunRayPM"), AppVersion)
	group := ""
	for _, c := range commands {
		if c.group != group {
			group = c.group
			fmt.Printf("\n%s\n", paint(colorBold, group))
		}
		fmt.Printf("  %s %s\n", padRight(c.names[0], 10), c.summary)
	}
	fmt.Print("\nA task is meant by @ and its id, or a part of its title. `help <command>` shows how a command is used.\n")
}

func runCommand(cfg *Config, pctx *PathContext, args []string) {
	if strings.HasPrefix(args[0], "@") {
		previewTasks(*cfg, pctx, strings.Join(args, " "))
		return
	}
	found := findCommand(args[0])
	if found == nil {
		fail("There is no command %q. `help` lists all of them.", args[0])
		return
	}
	found.run(cfg, pctx, args[1:])
}

func runLine(cfg *Config, pctx *PathContext, line string) {
	if strings.HasPrefix(line, "echo ") && strings.Contains(line, ">>") {
		handleEcho(*cfg, pctx, line)
	} else if args := parseCommandLine(line); len(args) > 0 {
		runCommand(cfg, pctx, args)
	}
}

func previewTasks(cfg Config, pctx *PathContext, query string) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return
	}
	states := taskStates(tasks)
	switch matches := filterTasksByQuery(query, tasks); len(matches) {
	case 0:
		fmt.Printf("No task matches %q.\n", query)
	case 1:
		printPreview(matches[0], states[matches[0].ID])
	default:
		printOptions(os.Stdout, matches, states)
	}
}

// ─── WORKSPACES ─────────────────────────────────────────────────────────────

func handleSpacesList(cfg Config, args []string) {
	spaces, err := fetchAllSpaces(cfg)
	if err != nil {
		fail("Loading the workspaces: %v", err)
		return
	}
	if hasFlag(args, "--json", "-j") {
		printJSON(spaces)
		return
	}
	if len(spaces) == 0 {
		fmt.Println("You have no workspace yet. Create one in the web app.")
		return
	}
	t := newTable("ID", "WORKSPACE", "ORGANIZATION", "")
	for _, space := range spaces {
		here := ""
		if space.ID == cfg.SpaceID {
			here = paint(colorGreen, "you are here")
		}
		t.add(paint(colorCyan, "@"+shortID(space.ID)), space.Name, firstNonEmpty(space.TenantName, space.TenantID), here)
	}
	t.print()
}

// findSpace finds a workspace by its id or name, or unless `exact` by a part of either.
func findSpace(query string, spaces []SpaceInfo, exact bool) *SpaceInfo {
	query = strings.ToLower(query)
	for _, fits := range []func(id, name string) bool{
		func(id, name string) bool { return id == query || name == query },
		func(id, name string) bool {
			return !exact && (strings.HasPrefix(id, query) || strings.HasPrefix(name, query))
		},
		func(id, name string) bool { return !exact && strings.Contains(name, query) },
	} {
		for _, space := range spaces {
			if fits(strings.ToLower(space.ID), strings.ToLower(space.Name)) {
				return &space
			}
		}
	}
	return nil
}

func handleCd(cfg *Config, pctx *PathContext, target string) {
	target = strings.TrimPrefix(strings.TrimSpace(target), "@")
	switch target {
	case "", "/", "~":
		leaveSpace(cfg, pctx)
		return
	case "..":
		if pctx.ActiveParent == nil {
			leaveSpace(cfg, pctx)
			return
		}
		if tasks, ok := activeTasks(*cfg, pctx); ok {
			parent, exists := indexTasks(tasks)[pctx.ActiveParent.ParentID]
			if pctx.ActiveParent = nil; exists {
				pctx.ActiveParent = &parent
			}
			fmt.Println(pctx.Breadcrumb())
		}
		return
	}

	spaces, err := fetchAllSpaces(*cfg)
	if err != nil {
		fail("Loading the workspaces: %v", err)
		return
	}
	space := findSpace(target, spaces, true)
	if space == nil && pctx.ActiveSpace != nil && shellTasks != nil { // a single command cannot stay in a container
		tasks, ok := activeTasks(*cfg, pctx)
		if !ok {
			return
		}
		if task, err := findTask(target, tasks); err == nil {
			pctx.ActiveParent = &task
			fmt.Println(pctx.Breadcrumb())
			return
		}
	}
	if space == nil {
		space = findSpace(target, spaces, false)
	}
	if space == nil {
		fail("No workspace or container matches %q.", target)
		return
	}
	*pctx = PathContext{ActiveSpace: space}
	saveSpace(cfg, space.ID)
	fmt.Println(pctx.Breadcrumb())
}

func leaveSpace(cfg *Config, pctx *PathContext) {
	*pctx = PathContext{}
	saveSpace(cfg, "")
	fmt.Println("/")
}

// ─── SHELL ──────────────────────────────────────────────────────────────────

// forgetTasks drops the kept list, which belongs to an account.
func forgetTasks() {
	if shellTasks != nil {
		*shellTasks = taskList{}
	}
}

// parseCommandLine splits a line at spaces, except inside quotes: touch "My new task" -d 5
func parseCommandLine(line string) []string {
	var args []string
	var current strings.Builder
	quote, hasArg := rune(0), false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			current.WriteRune(r)
		case r == '"' || r == '\'':
			quote, hasArg = r, true
		case r == ' ' || r == '\t':
			if hasArg {
				args = append(args, current.String())
				current.Reset()
				hasArg = false
			}
		default:
			current.WriteRune(r)
			hasArg = true
		}
	}
	if hasArg {
		args = append(args, current.String())
	}
	return args
}

func startShell(cfg *Config) {
	shellTasks = &taskList{}
	pctx := &PathContext{}
	enterError := enterStoredSpace(*cfg, pctx)

	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) { // commands from a file or another program
		for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
			line := strings.TrimSpace(lines.Text())
			if line == "exit" || line == "quit" {
				break
			}
			runLine(cfg, pctx, line)
		}
		os.Exit(exitCode)
	}

	fmt.Printf("%s %s, connected to %s\n", paint(colorGold+colorBold, "sunRayPM"), AppVersion, cfg.BaseURL)
	if cfg.Token == "" {
		fmt.Println("You are not signed in yet: `login`")
	} else if enterError != nil {
		fail("%v", enterError)
	}
	fmt.Print("`help` lists the commands, Tab completes them, `exit` ends the program.\n\n")

	normal, err := term.MakeRaw(fd)
	if err != nil {
		fail("Starting the shell: %v", err)
		return
	}
	defer func() { _ = term.Restore(fd, normal) }()
	terminal := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{os.Stdin, os.Stdout}, "")
	terminal.AutoCompleteCallback = func(line string, pos int, key rune) (string, int, bool) {
		if key != '\t' {
			return line, pos, false
		}
		completed := complete(*cfg, pctx, terminal, line[:pos])
		return completed + line[pos:], len(completed), true
	}
	for {
		terminal.SetPrompt(pctx.Prompt())
		line, err := terminal.ReadLine()
		line = strings.TrimSpace(line)
		if err != nil || line == "exit" || line == "quit" {
			return
		}
		_ = term.Restore(fd, normal)
		runLine(cfg, pctx, line)
		_, _ = term.MakeRaw(fd)
	}
}

// complete finishes the text before the cursor, or lists what it could become.
func complete(cfg Config, pctx *PathContext, w io.Writer, text string) string {
	var options []string
	start := 0
	switch at := strings.LastIndex(text, "@"); {
	case strings.HasPrefix(text, "cd "):
		start = len("cd ")
		spaces, _ := fetchAllSpaces(cfg)
		typed := strings.ToLower(strings.TrimPrefix(text[start:], "@"))
		for _, space := range spaces {
			if strings.HasPrefix(strings.ToLower(space.Name), typed) {
				options = append(options, space.Name)
			}
		}
		if len(options) > 1 {
			fmt.Fprintf(w, "\r\n  %s\r\n", strings.Join(options, "\r\n  "))
		}
	case at >= 0:
		if pctx.ActiveSpace == nil {
			return text
		}
		start = at
		tasks, err := fetchSpaceTasks(cfg, pctx.ActiveSpace)
		if err != nil {
			return text
		}
		matches := filterTasksByQuery(text[at:], tasks)
		for _, task := range matches {
			options = append(options, task.Ref())
		}
		if len(matches) > 1 {
			printOptions(w, matches, taskStates(tasks))
		}
	default:
		for _, c := range commands {
			if strings.HasPrefix(c.names[0], text) {
				options = append(options, c.names[0])
			}
		}
		if len(options) > 1 {
			fmt.Fprintf(w, "\r\n  %s\r\n", strings.Join(options, "  "))
		}
	}
	if len(options) == 1 {
		return text[:start] + options[0] + " "
	}
	if common := longestCommonPrefix(options); len(common) > len(text)-start {
		return text[:start] + common
	}
	return text
}

func handleCal() {
	now := time.Now()
	fmt.Printf("\n%s     %s %d%s\n", colorGold+colorBold, now.Month().String(), now.Year(), colorReset)
	fmt.Println(" Mo Tu We Th Fr Sa Su")
	firstDay := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	weekday := int(firstDay.Weekday())
	if weekday == 0 {
		weekday = 7
	}
	fmt.Print(strings.Repeat("   ", weekday-1))
	daysInMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, now.Location()).Day()
	for day := 1; day <= daysInMonth; day++ {
		if day == now.Day() {
			fmt.Printf("%s%2d%s ", colorGreen+colorBold, day, colorReset)
		} else {
			fmt.Printf("%2d ", day)
		}
		if (day+weekday-1)%7 == 0 {
			fmt.Println()
		}
	}
	fmt.Println()
}

func longestCommonPrefix(strs []string) string {
	if len(strs) == 0 {
		return ""
	}
	prefix := strs[0]
	for _, s := range strs[1:] {
		for !strings.HasPrefix(s, prefix) {
			if len(prefix) == 0 {
				return ""
			}
			_, size := utf8.DecodeLastRuneInString(prefix)
			prefix = prefix[:len(prefix)-size]
		}
	}
	return prefix
}
