package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/app"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/editor"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/sources"
	"go.asvdev.tech/herdr-tq/internal/store"

	"go.asvdev.tech/herdr-tq/internal/watch"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

type cmd struct {
	fs   *flag.FlagSet
	json *bool
}

func newCmd(name string) *cmd {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return &cmd{fs: fs, json: fs.Bool("json", false, "")}
}

// parse allows flags after positional arguments: `tq new "title" --ticket X`.
func (c *cmd) parse(args []string) ([]string, error) {
	var pos []string
	for {
		if err := c.fs.Parse(args); err != nil {
			return nil, usageError(err.Error())
		}
		args = c.fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

type usageError string

func (e usageError) Error() string { return string(e) }

// usageErr takes a literal English format; TestUsageFormatsTranslated checks the catalog has it.
func usageErr(format string, a ...any) error { return usageError(i18n.T(format, a...)) }

// subRefRe tells a subtask reference from a file path: L-12/a, 12/a, PROJ-500/a.
var subRefRe = regexp.MustCompile(`^(L-[0-9]+|[0-9]+|[A-Za-z][A-Za-z0-9_]*-[0-9]+|[A-Za-z0-9_.-]*#[0-9]+)/[a-z0-9][a-z0-9-]*$`)

// fileLine parses "path:line"; without a line number the line is 0.
func fileLine(arg string) (string, int) {
	if i := strings.LastIndex(arg, ":"); i > 0 {
		if n, err := strconv.Atoi(arg[i+1:]); err == nil && n > 0 {
			return arg[:i], n
		}
	}
	return arg, 0
}

func splitSub(ref string) (string, string, error) {
	task, sub, ok := strings.Cut(ref, "/")
	if !ok || task == "" || sub == "" {
		return "", "", usageErr("a subtask is written as <task>/<suffix>, e.g. PROJ-500/api")
	}
	return task, sub, nil
}

// startEditor is replaced in tests so that tq open does not open a real IDE.
var startEditor = editor.Start

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// help, init and setup run without a config, but should follow its language when there is one.
	if paths, err := config.DefaultPaths(); err == nil {
		if cfg, err := config.Load(paths.Config); err == nil {
			i18n.SetLanguage(cfg.Language)
		}
	}
	if len(args) > 0 && (args[0] == "version" || args[0] == "--version") {
		fmt.Fprintln(stdout, "tq", Version())
		return 0
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, helpText())
		return 0
	}
	paths, err := config.DefaultPaths()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if args[0] == "init" {
		return initConfig(paths.Config, args[1:], stdout, stderr)
	}
	if args[0] == "selfupdate" {
		return selfUpdate(ctx, stdout, stderr)
	}
	if args[0] == "setup" {
		from := ""
		if len(args) > 2 && args[1] == "--from" {
			from = args[2]
		}
		return setupAll(paths, from, stdout, stderr)
	}
	cfg, err := config.Load(paths.Config)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	i18n.SetLanguage(cfg.Language)
	st, err := store.Open(paths.DB(), paths.Changed())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	a := app.New(cfg, st, os.Getenv("TQ_ACTOR"))
	a.Runtime = &app.Runtime{Exec: newExec(), RunsDir: filepath.Join(paths.Data, "runs"), StartEditor: startEditor, FindApp: editor.FindApp}
	r := &runner{app: a, out: stdout, now: st.Now, cfg: cfg, st: st, paths: paths}
	// tq works without a tracker and CI digest: no title from the ticket, no build digest for the agent.
	set, err := sources.Build(cfg)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if t := set.Tracker; t != nil {
		a.Runtime.TicketIssue, a.Runtime.TicketStatus, a.Runtime.TicketMove = t.Issue, t.Status, t.Transition
	}
	a.Runtime.CIDigest = set.CIDigest
	return r.run(ctx, args, stderr)
}

// setupAll runs the steps that need no config, then enables the watcher with the loaded config.
func setupAll(paths config.Paths, from string, stdout, stderr io.Writer) int {
	var out strings.Builder
	ok := runSetup(paths, from, &out)
	fmt.Fprint(stdout, out.String())
	cfg, err := config.Load(paths.Config)
	if err != nil {
		fmt.Fprintln(stderr, "tq:", err)
		return 1
	}
	st, err := store.Open(paths.DB(), paths.Changed())
	if err != nil {
		fmt.Fprintln(stderr, "tq:", err)
		return 1
	}
	defer st.Close()
	r := &runner{app: app.New(cfg, st, ""), out: stdout, now: st.Now, cfg: cfg, st: st, paths: paths}
	if err := r.startWatch(); err != nil {
		fmt.Fprintln(stdout, "✗ watcher:", err)
		ok = false
	}
	if !ok {
		fmt.Fprintln(stdout, "\n"+i18n.T("There are problems — fix them and run tq setup again, it is repeatable."))
		return 1
	}
	fmt.Fprintln(stdout, "\n"+i18n.T("Done. An agent will help tune the config to you: the tq skill."))
	return 0
}

func printUpgrade(w io.Writer, added, hints []string) {
	if len(added) > 0 {
		fmt.Fprintln(w, i18n.T("new settings added from the example: %s", strings.Join(added, ", ")))
	}
	printHints(w, hints)
}

func printHints(w io.Writer, hints []string) {
	for _, h := range hints {
		fmt.Fprintln(w, "  "+i18n.T("hint: %s", h))
	}
}

func initConfig(path string, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "--example" {
		stdout.Write(config.Example())
		return 0
	}
	force, from := false, ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--force":
			force = true
		case args[i] == "--from" && i+1 < len(args):
			from = args[i+1]
			i++
		}
	}
	created, err := config.Init(path, force, from)
	switch {
	case err != nil:
		fmt.Fprintln(stderr, "tq:", err)
		return 1
	case created:
		fmt.Fprintln(stdout, i18n.T("config created: %s\nOpen it and adjust it to you: routes, post-release checks, profiles.", path))
	default:
		added, hints, err := config.Upgrade(path)
		if err != nil {
			fmt.Fprintln(stderr, "tq:", err)
			return 1
		}
		fmt.Fprintln(stdout, i18n.T("config already exists: %s", path))
		printUpgrade(stdout, added, hints)
	}
	return 0
}

type runner struct {
	cfg   config.Config
	st    *store.Store
	paths config.Paths
	app   *app.App
	out   io.Writer
	now   func() time.Time
	json  bool
}

func (r *runner) run(ctx context.Context, args []string, stderr io.Writer) int {
	err := r.dispatch(ctx, args)
	if err == nil {
		return 0
	}
	code, exit := "error", 1
	var nr *model.NeedsReasonError
	var ue usageError
	var ae *app.UsageError
	var violations []model.Violation
	switch {
	case errors.As(err, &nr):
		code, exit, violations = "needs_reason", 3, nr.Violations
	case errors.As(err, &ue), errors.As(err, &ae):
		code, exit = "usage", 2
	case errors.Is(err, store.ErrNotFound):
		code, exit = "not_found", 4
	case errors.Is(err, model.ErrUnknownStage), errors.Is(err, model.ErrSameStage), errors.Is(err, model.ErrCancelled), errors.Is(err, model.ErrAlreadyDone):
		code, exit = "rejected", 2
	}
	if r.json {
		r.print(map[string]any{"error": map[string]any{"code": code, "message": err.Error(), "violations": violations}})
	} else {
		fmt.Fprintln(stderr, "tq:", err)
		if code == "needs_reason" {
			fmt.Fprintln(stderr, i18n.T("repeat with --reason \"…\" if this is deliberate"))
		}
	}
	return exit
}

func (r *runner) print(v any) {
	enc := json.NewEncoder(r.out)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func (r *runner) dispatch(ctx context.Context, args []string) error {
	name, rest := args[0], args[1:]
	if slices.Contains(groups, name) {
		if len(rest) == 0 {
			return usageErr("tq %s: a subcommand is needed, see tq help", name)
		}
		name, rest = name+" "+rest[0], rest[1:]
	}
	c := newCmd(name)
	var (
		ticket      = c.fs.String("ticket", "", "")
		profile     = c.fs.String("profile", "", "")
		reason      = c.fs.String("reason", "", "")
		until       = c.fs.String("until", "", "")
		route       = c.fs.String("route", "", "")
		note        = c.fs.String("note", "", "")
		repo        = c.fs.String("repo", "", "")
		all         = c.fs.Bool("all", false, "")
		archived    = c.fs.Bool("archived", false, "")
		limit       = c.fs.Int("n", 30, "")
		answer      = c.fs.String("answer", "", "")
		runID       = c.fs.Int64("run", 0, "")
		trust       = c.fs.Bool("trust", false, "")
		attach      = c.fs.Bool("attach", false, "")
		fresh       = c.fs.Bool("new", false, "")
		title       = c.fs.String("title", "", "")
		order       = c.fs.Int("order", 0, "")
		tpl         = c.fs.String("check-template", "", "")
		text        = c.fs.String("check-text", "", "")
		file        = c.fs.String("file", "", "")
		toPrint     = c.fs.Bool("print", false, "")
		export      = c.fs.Bool("export", false, "")
		commit      = c.fs.String("commit", "", "")
		failed      = c.fs.Bool("fail", false, "")
		sigText     = c.fs.String("text", "", "")
		sigURL      = c.fs.String("url", "", "")
		maxRun      = c.fs.Int("max", 0, "")
		dryRun      = c.fs.Bool("check", false, "")
		halt        = c.fs.Bool("stop", false, "")
		closeDone   = c.fs.Bool("close", false, "")
		final       = c.fs.Bool("final", false, "")
		forPipeline = c.fs.Bool("pipeline", false, "")
		skip        multi
		after       multi
		drop        multi
	)
	c.fs.Var(&skip, "skip", "")
	c.fs.Var(&after, "after", "")
	c.fs.Var(&drop, "drop-after", "")
	pos, err := c.parse(rest)
	r.json = *c.json
	if err != nil {
		return err
	}
	cmd, ok := lookup(name)
	if !ok {
		return usageErr("tq %s: no such command, see tq help", name)
	}
	var bad []string
	c.fs.Visit(func(f *flag.Flag) {
		if f.Name != "json" && !cmd.allows(f.Name) {
			bad = append(bad, "--"+f.Name)
		}
	})
	if len(bad) > 0 {
		return usageErr("tq %s: extra flags %s", name, strings.Join(bad, " "))
	}
	if len(pos) < cmd.min {
		return usageErr("usage: %s", cmd.usage())
	}

	switch name {
	case "new":
		if len(pos) == 0 && *ticket == "" {
			return usageErr("usage: %s", cmd.usage())
		}
		res, err := r.app.NewTask(ctx, strings.Join(pos, " "), *ticket, *profile)
		if err != nil {
			return err
		}
		return r.created(res)
	case "import":
		var results []app.Created
		for _, key := range pos {
			res, err := r.app.NewTask(ctx, "", key, *profile)
			if err != nil {
				return err
			}
			results = append(results, res)
		}
		if r.json {
			r.print(results)
			return nil
		}
		for _, res := range results {
			r.created(res)
		}
		return nil
	case "list", "board":
		scope := app.ScopeActive
		switch {
		case *archived:
			scope = app.ScopeArchived
		case *all:
			scope = app.ScopeBoard
		}
		b, err := r.app.Board(ctx, scope)
		if err != nil {
			return err
		}
		if name == "board" || r.json {
			if name == "list" {
				r.print(b.Tasks)
				return nil
			}
			if st, ok := watch.LoadStatus(r.paths.Data); ok {
				b.Watch, _ = json.Marshal(st)
			}
			b.DataDir = r.paths.Data
			b.Update = r.updateAvailable()
			r.print(b)
			return nil
		}
		r.list(b.Tasks)
		if tag := r.updateAvailable(); tag != "" {
			fmt.Fprintln(r.out, "\n"+i18n.T("tq %s is out: tq selfupdate", tag))
		}
		return nil
	case "show":
		return r.task(r.app.Show(ctx, pos[0]))
	case "start":
		return r.task(r.app.StartTask(ctx, pos[0]))
	case "pipeline":
		opts := app.PipelineOptions{Until: *until, Max: *maxRun, Close: *closeDone}
		switch {
		case *halt:
			return r.task(r.app.StopPipeline(ctx, pos[0]))
		case *dryRun:
			check, err := r.app.CheckPipeline(ctx, pos[0], opts)
			if err != nil {
				return err
			}
			if r.json {
				r.print(check)
			} else {
				r.pipelineCheck(check)
			}
			return nil
		}
		v, check, err := r.app.StartPipeline(ctx, pos[0], opts)
		if err != nil {
			return err
		}
		if !r.json {
			for _, w := range check.Warnings {
				fmt.Fprintln(r.out, i18n.T("will wait: %s", w))
			}
		}
		return r.task(v, nil)
	case "pause":
		t, err := parseUntil(*until, r.now())
		if err != nil {
			return err
		}
		return r.task(r.app.PauseTask(ctx, pos[0], t, *reason))
	case "unpause":
		return r.task(r.app.UnpauseTask(ctx, pos[0]))
	case "edit":
		return r.edit(ctx, pos[0], *file, *toPrint, *export)
	case "rename":
		return r.task(r.app.RenameTask(ctx, pos[0], strings.Join(pos[1:], " ")))
	case "close":
		return r.task(r.app.CloseTask(ctx, pos[0], *reason))
	case "reopen":
		return r.task(r.app.ReopenTask(ctx, pos[0]))
	case "dir show":
		dir, err := r.app.TaskDir(ctx, pos[0])
		if err != nil {
			return err
		}
		if r.json {
			r.print(map[string]string{"dir": dir})
			return nil
		}
		fmt.Fprintln(r.out, dir)
		return nil
	case "dir rm":
		res, err := r.app.RemoveTaskDir(ctx, pos[0], *reason)
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		if res.Dir == "" {
			fmt.Fprintln(r.out, i18n.T("%s: no folder", res.Task))
			return nil
		}
		fmt.Fprintln(r.out, i18n.T("%s: folder %s removed", res.Task, res.Dir))
		return nil
	case "log":
		events, err := r.app.Log(ctx, pos[0], *limit)
		if err != nil {
			return err
		}
		if r.json {
			r.print(events)
			return nil
		}
		for _, e := range events {
			sub := ""
			if e.Sub != "" {
				sub = "/" + e.Sub
			}
			fmt.Fprintf(r.out, "%s  %-6s %-16s %s %s\n", e.At.Local().Format("02.01 15:04"), e.Actor, e.Type, sub, e.Payload)
		}
		return nil
	case "adapter check":
		var task string
		if len(pos) > 1 {
			task = pos[1]
		}
		return r.adapterCheck(ctx, pos[0], task)
	case "watch":
		return r.watchCmd(ctx, pos)
	case "session":
		res, err := r.app.StartPlanner(ctx, pos[0], *forPipeline)
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		if res.Reused {
			fmt.Fprintln(r.out, i18n.T("%s: the task session is already open (terminal %s)", res.Task, res.Terminal))
			return nil
		}
		fmt.Fprintln(r.out, i18n.T("%s: the task session is open (terminal %s)", res.Task, res.Terminal))
		return nil
	case "stop":
		res, err := r.app.StopTask(ctx, pos[0])
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		fmt.Fprintln(r.out, i18n.T("agent tabs closed: %d", res.Tabs))
		for _, w := range res.Worktrees {
			fmt.Fprintln(r.out, i18n.T("worktree removed: %s (the branch is kept)", w))
		}
		for _, k := range res.Kept {
			fmt.Fprintln(r.out, i18n.T("left untouched: %s", k))
		}
		return nil
	case "run":
		task, sub, err := splitSub(pos[0])
		if err != nil {
			return err
		}
		start := r.app.StartAgent
		switch {
		case *attach && *fresh:
			return usageErr("--attach or --new, not both")
		case *attach:
			start = r.app.AttachAgent
		case *fresh:
			start = r.app.StartFresh
		}
		res, err := start(ctx, task, sub)
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		fmt.Fprintln(r.out, i18n.T("%s/%s: agent started (terminal %s, run %d)", res.Task.Key, res.Suffix, res.Terminal, res.Run))
		if res.Worktree != "" {
			fmt.Fprintf(r.out, "  worktree %s\n", res.Worktree)
		}
		fmt.Fprintln(r.out, "  "+i18n.T("brief %s", res.Brief))
		return nil
	case "report":
		cwd, _ := os.Getwd()
		res, err := r.app.Report(ctx, *runID, cwd, model.Outcome(pos[0]), strings.Join(pos[1:], " "), *commit)
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		if res.To != "" {
			fmt.Fprintf(r.out, "%s/%s → %s\n", res.Task.Key, res.Suffix, res.To)
		} else {
			fmt.Fprintln(r.out, i18n.T("%s/%s: report accepted, a request is open for the human", res.Task.Key, res.Suffix))
		}
		return nil
	case "ask":
		cwd, _ := os.Getwd()
		id, err := r.app.Ask(ctx, *runID, cwd, strings.Join(pos, " "))
		if err != nil {
			return err
		}
		if r.json {
			r.print(map[string]any{"request": id})
			return nil
		}
		fmt.Fprintln(r.out, i18n.T("question %d passed to the human; the answer will come here as a message", id))
		return nil
	case "link pr":
		cwd, _ := os.Getwd()
		return r.task(r.app.LinkPR(ctx, *runID, cwd, pos[0]))
	case "resolve":
		id, err := strconv.ParseInt(pos[0], 10, 64)
		if err != nil {
			return usageErr("request id: %s", pos[0])
		}
		return r.task(r.app.Resolve(ctx, id, *answer))
	case "sub update":
		task, sub, err := splitSub(pos[0])
		if err != nil {
			return err
		}
		set := map[string]bool{}
		c.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
		if len(set) == 0 || (len(set) == 1 && set["json"]) {
			return usageErr("what to change: --title, --note, --repo, --trust, --order, --after, --drop-after, --final, --check-template or --check-text")
		}
		var patch app.SubPatch
		if set["title"] {
			patch.Title = title
		}
		if set["note"] {
			patch.Note = note
		}
		if set["repo"] {
			patch.Repo = repo
		}
		patch.Trust = *trust
		if set["final"] {
			patch.Final = final
		}
		if set["order"] {
			patch.Order = order
		}
		patch.After, patch.DropAfter = after, drop
		if set["check-template"] || set["check-text"] {
			patch.Check = &app.CheckSpec{Template: *tpl}
			if set["check-text"] {
				patch.Check.Text = text
			}
		}
		v, err := r.app.UpdateSub(ctx, task, sub, patch)
		if err != nil {
			return err
		}
		return r.task(v, nil)
	case "sub add":
		res, err := r.app.AddSub(ctx, pos[0], app.SubSpec{
			Suffix: pos[1], Title: strings.Join(pos[2:], " "), Route: *route, Repo: *repo, Skip: skip, After: after, Note: *note, Final: *final,
		})
		if err != nil {
			return err
		}
		return r.subCreated(res)
	case "signal":
		task, sub, err := splitSub(pos[0])
		if err != nil {
			return err
		}
		return r.task(r.app.Signal(ctx, task, sub, app.SignalFact{Name: pos[1], Done: !*failed, Failed: *failed, Text: *sigText, URL: *sigURL}))
	case "move":
		task, sub, err := splitSub(pos[0])
		if err != nil {
			return err
		}
		res, err := r.app.MoveSub(ctx, task, sub, pos[1], *reason)
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		fmt.Fprintf(r.out, "%s/%s: %s → %s\n", res.Task.Key, res.Suffix, res.From, res.To)
		for _, v := range res.Violations {
			fmt.Fprintln(r.out, "  "+i18n.T("bypassing the rule (%s): %s", *reason, v.Message))
		}
		if slices.Contains(res.Effects, model.EffectStartAgent) {
			fmt.Fprintln(r.out, "  "+i18n.T("start the stage agent: tq run %s/%s", res.Task.Key, res.Suffix))
		}
		if res.TaskStarted {
			fmt.Fprintln(r.out, "  "+i18n.T("task %s taken into work", res.Task.Key))
		}
		return nil
	case "sub cancel":
		task, sub, err := splitSub(pos[0])
		if err != nil {
			return err
		}
		return r.task(r.app.CancelSub(ctx, task, sub, *reason))
	case "worktree add":
		var task, sub string
		if len(pos) > 1 {
			if task, sub, err = splitSub(pos[0]); err != nil {
				return err
			}
			pos = pos[1:]
		}
		cwd, _ := os.Getwd()
		path, err := r.app.AddWorktree(ctx, task, sub, cwd, pos[0])
		if err != nil {
			return err
		}
		if r.json {
			r.print(map[string]string{"worktree": path})
			return nil
		}
		fmt.Fprintln(r.out, path)
		return nil
	case "open":
		var task, sub string
		if len(pos) > 0 && subRefRe.MatchString(pos[0]) {
			task, sub, _ = splitSub(pos[0])
			pos = pos[1:]
		}
		if len(pos) > 1 {
			return usageErr("usage: %s", cmd.usage())
		}
		file, line := "", 0
		if len(pos) == 1 {
			file, line = fileLine(pos[0])
		}
		cwd, _ := os.Getwd()
		res, err := r.app.OpenInEditor(ctx, task, sub, cwd, file, line)
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		fmt.Fprintln(r.out, i18n.T("opened in %s: %s", res.Editor, cmp.Or(res.File, res.Dir)))
		return nil
	case "sub stop":
		task, sub, err := splitSub(pos[0])
		if err != nil {
			return err
		}
		res, err := r.app.StopAgents(ctx, task, sub)
		if err != nil {
			return err
		}
		if r.json {
			r.print(res)
			return nil
		}
		fmt.Fprintln(r.out, i18n.T("agent tabs closed: %d", res.Tabs))
		for _, w := range res.Worktrees {
			fmt.Fprintln(r.out, i18n.T("worktree removed: %s (the branch is kept)", w))
		}
		return nil
	case "check add":
		return r.task(r.app.CheckAdd(ctx, pos[0], strings.Join(pos[1:], " ")))
	case "check done", "check undo":
		n, err := strconv.Atoi(pos[1])
		if err != nil {
			return usageErr("item number: %s", pos[1])
		}
		return r.task(r.app.CheckSet(ctx, pos[0], n, name == "check done"))
	case "check promote":
		n, err := strconv.Atoi(pos[1])
		if err != nil {
			return usageErr("item number: %s", pos[1])
		}
		res, err := r.app.CheckPromote(ctx, pos[0], n, pos[2], *route, *repo)
		if err != nil {
			return err
		}
		return r.subCreated(res)
	}
	return usageErr("unknown command %q, see tq help", name)
}

// parseUntil takes a date YYYY-MM-DD (start of the local day) or "in N days".
func parseUntil(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, usageErr("--until YYYY-MM-DD or Nd is required")
	}
	if d, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return d.UTC(), nil
	}
	var n int
	if _, err := fmt.Sscanf(s, "%dd", &n); err == nil && n > 0 && fmt.Sprintf("%dd", n) == s {
		return now.Add(time.Duration(n) * 24 * time.Hour), nil
	}
	return time.Time{}, usageErr("--until %q: expected YYYY-MM-DD or Nd", s)
}

// Replaced in tests: they must not reach real trackers, hosting and Herdr.
var (
	newExec = func() agents.Executor { return agents.Herdr{} }
)
