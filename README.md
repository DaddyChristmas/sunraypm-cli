# sunRayPM CLI (`sunraypm`)

> Terminal client for **[sunRayPM](https://sunraypm.com)**.

[![Go Version](https://img.shields.io/badge/go-1.26+-blue.svg)](https://golang.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

---

## 🚀 Quick Install

### Via Go
```bash
go install github.com/DaddyChristmas/sunraypm-cli@latest
```

### Via Binary Installer
```bash
curl -fsSL https://raw.githubusercontent.com/DaddyChristmas/sunraypm-cli/main/install.sh | bash
```

---

## 💻 How it works

Workspaces and containers are used like folders. Without arguments `sunraypm` starts a shell with
completion (Tab); with arguments it runs one command.

```text
$ sunraypm cd @roof
/Demo Org/Roof project

$ sunraypm ls
  ID              TITLE          STATE        PROGRESS  DAYS  DATES                    COST
  @615f8660  [T]  Order timber   done         100%      5     2026-12-27 → 2026-12-27  €4,000
  @a8104d1b  [T]  Build frame    in progress   40%      8     2026-12-27 → 2027-01-04  €9,000
  @a4be2d6a  [T]  Cover roof     blocked        0%      10    2027-01-04 → 2027-01-14  €12,000
```

A task is meant by `@` and its id, the start of it, or a part of its title: `@a4be`, `@"cover roof"`,
`@cover`. If several tasks fit, nothing is changed and the CLI lists them.

---

## 🛠️ Commands

`help <command>` shows how a command is used.

### Look around
```text
ls [-kb | -gnt | -tree] [--json] [@container]   List workspaces or tasks, or show them as board, timeline or tree
cd <@workspace | @container | .. | />           Enter a workspace, or in the shell a container
pwd                                             Show where you are
cat <@task>                                     Show everything about a task
kanban | gantt | tree [@container]              Board, timeline by date with the critical path, structure
spaces [--json]                                 List your workspaces
```

### Change tasks
```text
touch "Title" [-d <days>] [-s <YYYY-MM-DD>] [-c <cost>] [-cur <EUR>]
mkdir "Title" [-g | -m]                         Create a board, a timeline (-g) or a milestone (-m)
set <@task> [progress=50] [days=5] [offset=2] [start=2027-03-01] [finish=2027-03-06]
            [planned=1200] [actual=900] [currency=EUR] [distribution=linear|on_start|on_finish]
done <@task...>                                 Mark tasks as done
chmod <0-100> <@task...>                        Set the progress
note <@task> "Text"                             Add a note (in the shell also: echo "Text" >> @task)
mv <@task> <@container | / | "New title">       Move or rename
cp <@task> ["New title"]                        Copy
rm [-r] <@task...>                              Delete (-r with everything inside)
ln [-d] <@first> <@next>                        Let a task wait for another one (-d ends it)
shift <+Nd | -Nd> <@task...>                    Move the planned dates
bulk <done | reopen | rm> <@task...>
```

### Manage the project
The figures follow the same rules as the web app.
```text
evm [--json]                                    Earned value: BAC, PV, EV, AC, CPI, SPI, EAC, VAC
scurve                                          Planned, earned and spent value over time
mbe [--json]                                    Management by exception: costs, dates, progress, blockers, risks
mbe limits [cost_overrun_pct=15] ...            Show or change the limits of the workspace
cpm [-a]                                        Critical path (-a with the slack of all tasks)
sprint [-a]                                     Running sprints and velocity (-a with finished ones)
burndown [sprint name]                          Work left per day of a sprint
risk [ls | top | matrix]                        Logged risks with expected loss, and the forecast
risk inspect <@task>
risk log "Title" -l <1-5> -i <1-5> [-task <@task>] [-c <category>] [-cost <amount>] [-delay <days>]
                 [-review <YYYY-MM-DD>] [-plan "Text"]
risk set <risk> [identified | mitigating | accepted | closed] [-l ...] [-i ...] ...
risk rm <risk>
raci <@container>                               Who is responsible for what
workload                                        Workload of the team, or your own
dispatch <@task>                                Sheet with all open steps up to a task
report                                          Status report as Markdown
export [space | user] [--json | --md]           The workspace, or everything stored about you
```

### Search and program
```text
grep <text>                                     Find tasks by title or notes
find [-type <type>] [-overdue] [-blocked] [-done] [-todo]
head | tail [-n <count>], wc, top, sunny, cal
login, logout, status, ping, update, version, help [command]
```

---

## 🤖 In scripts

A command that fails ends with an exit code other than 0 and writes the reason to stderr. Output to
files and pipes has no colors.

```bash
sunraypm report > status.md
sunraypm mbe --json | jq '.exceptions[] | select(.severity == "critical") | .title'
```

---

## ⚙️ Configuration & Environment

Your sign-in is stored in `~/.sunraypm/config.json`, readable only by you. `logout` removes it.

You can also override settings via environment variables:

```bash
export SUNRAYPM_API_URL="https://api.sunraypm.com" # Default: https://api.sunraypm.com
export SUNRAYPM_TOKEN="<your_jwt_token>"
export SUNRAYPM_SPACE_ID="<default_space_id>"
export NO_COLOR=1                                  # Output without colors
```

---

## 📄 License & Intellectual Property

- This client utility (`sunraypm-cli`) is open source under the **MIT License**.
- **sunRayPM** and the core sunRayPM cloud platform, scheduling engines, and server architecture are Copyright © 2026 sunRayPM (DaddyChristmas). All rights reserved.
