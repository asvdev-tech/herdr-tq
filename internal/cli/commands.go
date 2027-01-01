package cli

import (
	"fmt"
	"slices"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// command is a tq command; help, argument checks and allowed flags are all built from this table.
// Texts are English and translated at render time.
type command struct {
	group string
	name  string   // "sub add", "check done|undo"
	args  string   // positional arguments in help
	min   int      // how many positional arguments are required
	flags []string // flags in help: "route R", "trust"; the name is the first word
	help  string
	more  []string // detail lines under the command
}

const (
	groupTasks     = "Tasks"
	groupSubtasks  = "Subtasks (<task>/<suffix>, e.g. PROJ-500/api)"
	groupAgents    = "For agents (from their own worktree; otherwise --run N)"
	groupChecklist = "Checklist"
)

var commands = []command{
	{group: "", name: "setup", flags: []string{"from EXAMPLE"}, help: "install everything: config, board mod in Herdr app, watcher; --from — your own config example, e.g. your company's"},
	{group: "", name: "version", help: "print the tq version"},
	{group: "", name: "selfupdate", help: "update tq to the latest release and rerun tq setup"},
	{group: "", name: "init", flags: []string{"force", "from EXAMPLE"}, help: "only create ~/.config/tq/config.toml from the example"},

	{group: groupTasks, name: "new", args: "<title>", flags: []string{"ticket KEY", "profile P"}},
	{group: groupTasks, name: "import", args: "<KEY>...", min: 1, flags: []string{"profile P"}},
	{group: groupTasks, name: "list", flags: []string{"all", "archived"}, help: "tasks in progress; --all with the closed ones on the board, --archived only the archive"},
	{group: groupTasks, name: "show", args: "<task>", min: 1},
	{group: groupTasks, name: "board", flags: []string{"all", "archived"}, help: "everything for the board as one JSON"},
	{group: groupTasks, name: "start", args: "<task>", min: 1},
	{group: groupTasks, name: "pipeline", args: "<task>", min: 1, flags: []string{"until Stage", "max N", "close", "check", "stop"},
		help: "start the subtasks as their dependencies allow, at most [pipeline] max_agents agents on the board",
		more: []string{
			"--until Stage — finished when every subtask got there (by default the end of its route); --max N — the task's own limit",
			"--close — once a subtask is Done, close its agent tabs and remove its worktrees, unless something is unsaved there",
			"--check — only show what would stop it; --stop — start no more agents, the running ones go on",
		}},
	{group: groupTasks, name: "pause", args: "<task>", min: 1, flags: []string{"until YYYY-MM-DD|Nd", "reason R"}},
	{group: groupTasks, name: "unpause", args: "<task>", min: 1},
	{group: groupTasks, name: "rename", args: "<task> <title>", min: 2, help: "fix the task title; for subtasks — tq sub update --title"},
	{group: groupTasks, name: "edit", args: "<task>", min: 1, flags: []string{"file F|-", "print", "export"},
		help: "the whole task as TOML: title, ticket, profile, checklist, subtasks — edited in one transaction",
		more: []string{"no flags — open in $EDITOR; --print — print; --file — apply a file (- — stdin); --export — file into the task folder, path to the output"}},
	{group: groupTasks, name: "close", args: "<task>", min: 1, flags: []string{"reason R"}, help: "without \"can be closed\" a reason is required"},
	{group: groupTasks, name: "reopen", args: "<task>", min: 1},
	{group: groupTasks, name: "stop", args: "<task>", min: 1, help: "close the task's sessions and clean up after closed subtasks"},
	{group: groupTasks, name: "dir show", args: "<task>", min: 1, help: "task folder for artifacts; creates it if missing"},
	{group: groupTasks, name: "dir rm", args: "<task>", min: 1, flags: []string{"reason R"}, help: "remove the task folder; a non-empty one — with a reason"},
	{group: groupTasks, name: "log", args: "<task>", min: 1, flags: []string{"n 30"}},
	{group: groupTasks, name: "watch", args: "[start|stop|status]", help: "watcher pass now; start | stop | status — on a schedule"},
	{group: groupTasks, name: "adapter check", args: "prs|releases|images|notices|signals [<task>]", min: 1,
		help: "call the adapter from [adapters] and check its answer against the contract (~/.agents/skills/tq/references/adapters.md)",
		more: []string{"without a task — on a sample task with one merged PR"}},
	{group: groupTasks, name: "resolve", args: "<request id>", min: 1, flags: []string{"answer text"}, help: "close a request from \"needs me\""},

	{group: groupSubtasks, name: "sub add", args: "<task> <suffix> <title>", min: 3,
		flags: []string{"route R", "repo PATH", "skip Stage", "after SUFFIX[:Stage]", "note \"what was decided\"", "final"},
		more:  []string{"--final — the subtask that sums the task up: starts once the others got to the pipeline's stage (route summary)"}},
	{group: groupSubtasks, name: "sub update", args: "<task>/<suffix>", min: 1,
		flags: []string{"title", "note", "repo", "trust", "order", "after", "drop-after", "final", "check-template", "check-text"},
		help:  "change a subtask in one transaction; flags can be combined:",
		more: []string{
			"--title T            title",
			"--note \"…\"           what was decided: goes into the subtask's agent briefs",
			"--repo PATH [--trust]  local clone to make the worktree from; --trust — I trust the repository (alone — the subtask's one)",
			"--order N            place in the execution order (number on the card)",
			"--after api[:Stage]  dependency: start after api (may repeat); adds to the existing ones",
			"--drop-after api     remove the dependency on api (may repeat); replace the list: --drop-after api --after db",
			"--final[=false]      the subtask that sums the task up: waits for all the others",
			"--check-template T | --check-text \"…\"   what to check after the release",
		}},
	{group: groupSubtasks, name: "move", args: "<task>/<suffix> <stage>", min: 2, flags: []string{"reason R"}},
	{group: groupSubtasks, name: "signal", args: "<task>/<suffix> <name>", min: 2, flags: []string{"fail", "text \"…\"", "url URL"},
		help: "the event a stage with until = \"signal\" waits for has happened: the subtask moves on",
		more: []string{"--fail — it went wrong: a request to me, or with wake to the agent; --text — what happened, --url — a link"}},
	{group: groupSubtasks, name: "sub cancel", args: "<task>/<suffix>", min: 1, flags: []string{"reason R"}},
	{group: groupSubtasks, name: "sub stop", args: "<task>/<suffix>", min: 1, help: "close the subtask's agent tabs"},
	{group: groupSubtasks, name: "open", args: "[<task>/<suffix>] [file[:line]]",
		help: "open the worktree or a file in the IDE from the config (editor)",
		more: []string{"without a subtask — the one whose worktree you are in; the path is relative to the current directory or the worktree root"}},
	{group: groupSubtasks, name: "session", args: "<task>", min: 1, flags: []string{"pipeline"}, help: "a session with an agent on the whole task: context, solution, subtasks",
		more: []string{"--pipeline — the session checks the task before a pipeline run, asks me and starts it after my ok"}},
	{group: groupSubtasks, name: "run", args: "<task>/<suffix>", min: 1, flags: []string{"attach", "new"},
		help: "start the current stage's agent; continues the stage's session if there is one",
		more: []string{"--attach — take the open session without a new brief, only tell the agent the stage; --new — a new session in a new tab"}},

	{group: groupAgents, name: "report", args: `success|fail|changes|pass|degraded "summary"`, min: 2, flags: []string{"run N", "commit SHA"},
		help: "on a push stage success records the commit in the default branch: the worktree HEAD or --commit"},
	{group: groupAgents, name: "ask", args: `"question"`, min: 1, flags: []string{"run N"}},
	{group: groupAgents, name: "worktree add", args: "[<task>/<suffix>] <path to clone>", min: 1,
		help: "one more repository of the subtask: a worktree on its branch; prints the path"},
	{group: groupAgents, name: "link pr", args: "<link>", min: 1, flags: []string{"run N"}},

	{group: groupChecklist, name: "check add", args: "<task> <text>", min: 2},
	{group: groupChecklist, name: "check done|undo", args: "<task> <N>", min: 2},
	{group: groupChecklist, name: "check promote", args: "<task> <N> <suffix>", min: 3, flags: []string{"route R", "repo PATH"}},
}

// groups are the two-word commands: "sub add", "check done", "link pr".
var groups = []string{"sub", "check", "link", "worktree", "dir", "adapter"}

// names are how the command is typed: "check done|undo" is "check done" and "check undo".
func (c command) names() []string {
	head, tail, two := strings.Cut(c.name, " ")
	if !two {
		return []string{c.name}
	}
	var out []string
	for _, t := range strings.Split(tail, "|") {
		out = append(out, head+" "+t)
	}
	return out
}

func lookup(name string) (command, bool) {
	for _, c := range commands {
		if slices.Contains(c.names(), name) {
			return c, true
		}
	}
	return command{}, false
}

// usage is how the command is called, for errors and help.
func (c command) usage() string {
	parts := []string{"tq", c.name}
	if c.args != "" {
		parts = append(parts, i18n.T(c.args))
	}
	if len(c.more) == 0 {
		for _, f := range c.flags {
			parts = append(parts, "[--"+i18n.T(f)+"]")
		}
	} else if len(c.flags) > 0 {
		parts = append(parts, i18n.T("[flags]"))
	}
	return strings.Join(parts, " ")
}

func (c command) allows(flag string) bool {
	return slices.ContainsFunc(c.flags, func(f string) bool { return strings.Fields(f)[0] == flag })
}

func helpText() string {
	var b strings.Builder
	b.WriteString(i18n.T("tq — a registry of tasks and subtasks") + "\n")
	group := "-"
	for _, c := range commands {
		if c.group != group {
			group = c.group
			b.WriteString("\n")
			if group != "" {
				b.WriteString(i18n.T(group) + ":\n")
			}
		}
		line := "  " + c.usage()
		if c.help != "" {
			line = fmt.Sprintf("%-40s %s", line, i18n.T(c.help))
		}
		b.WriteString(line + "\n")
		for _, m := range c.more {
			b.WriteString("      " + i18n.T(m) + "\n")
		}
	}
	b.WriteString("\n" + i18n.T("Every command has --json. A task can be named L-12, 12 or by its ticket key.") + "\n")
	return b.String()
}
