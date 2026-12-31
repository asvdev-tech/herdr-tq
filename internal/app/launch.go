package app

import (
	"context"
	"crypto/rand"
	"fmt"
	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type RunStarted struct {
	Task     TaskView `json:"task"`
	Suffix   string   `json:"suffix"`
	Run      int64    `json:"run"`
	Terminal string   `json:"terminal"`
	Worktree string   `json:"worktree,omitempty"`
	Brief    string   `json:"brief"`
}

// StartAgent starts the agent of the subtask's current stage: worktree, brief, tab or background.
func (a *App) StartAgent(ctx context.Context, taskRef, suffix string) (RunStarted, error) {
	return a.startAgent(ctx, taskRef, suffix, startContinue, "")
}

// moved is a subtask an agent's report or the watcher moved to stage, not me.
type moved struct{ task, suffix, stage string }

// autostart starts the agent of a stage the subtask was moved to by an agent or the watcher: the pipeline does not
// wait for me. A stage with start_after waits for its own event; a failed start is a request to me.
func (a *App) autostart(ctx context.Context, m moved) (RunStarted, bool) {
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return RunStarted{}, false
	}
	var c claim
	skip := false
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, s, err := a.taskSub(tx, m.task, m.suffix)
		if err != nil {
			return err
		}
		if st, _ := a.cfg.Routes[s.Route].Stage(m.stage); st.Handler != model.HandlerAgent || st.StartAfter != "" {
			skip = true
			return nil
		}
		room, err := a.pipelineRoom(tx, t)
		if err != nil || !room {
			skip = true
			return err
		}
		c, err = a.claimRun(tx, t, s)
		return err
	})
	if skip {
		return RunStarted{}, false
	}
	started := RunStarted{}
	if err == nil {
		started, err = a.launch(ctx, c, startContinue, "")
	}
	if err != nil {
		a.startFailed(ctx, m.task, m.suffix, m.stage, err)
		return RunStarted{}, false
	}
	return started, true
}

// startFailed: an agent tq started by itself did not start, so I am asked to start it.
func (a *App) startFailed(ctx context.Context, task, suffix, stage string, cause error) {
	a.store.Write(ctx, func(tx *store.Tx) error {
		t, s, err := a.taskSub(tx, task, suffix)
		if err != nil {
			return err
		}
		_, err = tx.OpenRequestOnce(t.ID, &s.ID, model.ReqStalled, i18n.T("Could not start the agent of stage %s: %v. To start it: tq run %s/%s", stage, cause, task, suffix), "autostart:"+stage)
		return err
	})
}

// autostartAll also advances pipelines: the moves may have done what other subtasks wait for.
func (a *App) autostartAll(ctx context.Context, ms []moved) {
	for _, m := range ms {
		a.autostart(ctx, m)
	}
	if len(ms) > 0 {
		a.AdvancePipelines(ctx)
	}
}

// openSession is the live session of the subtask's current stage when tq does not drive it: the subtask waits
// at a tab agent stage without a run.
func (a *App) openSession(ctx context.Context, s store.Subtask) (store.Run, bool) {
	st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
	if a.Runtime == nil || a.Runtime.Exec == nil || s.Status != model.SubActive || st.Handler != model.HandlerAgent ||
		st.Background || (s.Phase != model.PhaseReady && s.Phase != model.PhaseFailed) {
		return store.Run{}, false
	}
	if a.store.Read(ctx, func(tx *store.Tx) error { _, err := tx.ActiveRun(s.ID); return err }) == nil {
		return store.Run{}, false
	}
	return a.previousTab(ctx, s, st, 0, s.Worktree)
}

// adopt makes the session the stage's run without a word to the agent: I gave it the task in its tab myself,
// so my requests it answers close.
func (a *App) adopt(ctx context.Context, s store.Subtask, prev store.Run, by string) (int64, error) {
	var id int64
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		run, err := tx.InsertRun(store.Run{SubID: s.ID, Stage: s.Stage, Mode: model.RunTab, Agent: prev.Agent, Terminal: prev.Terminal, Session: prev.Session})
		if err != nil {
			return err
		}
		id = run.ID
		if err := tx.SetSubPhase(s.ID, model.PhaseRunning); err != nil {
			return err
		}
		for _, k := range []model.RequestKind{model.ReqRounds, model.ReqFailure} {
			if _, err := tx.CloseRequests(s.TaskID, &s.ID, k); err != nil {
				return err
			}
		}
		return tx.AddEvent(s.TaskID, &s.ID, a.Actor, "agent.attached", payload(map[string]any{"run": run.ID, "terminal": prev.Terminal, "stage": s.Stage, "by": by}))
	})
	return id, err
}

// adoptAt: an agent without a run reports from its worktree (told in its tab after the round limit or a failure).
func (a *App) adoptAt(ctx context.Context, cwd string) int64 {
	var s store.Subtask
	if cwd == "" || a.store.Read(ctx, func(tx *store.Tx) error { var err error; s, err = tx.SubByWorktree(cwd); return err }) != nil {
		return 0
	}
	prev, ok := a.openSession(ctx, s)
	if !ok {
		return 0
	}
	id, _ := a.adopt(ctx, s, prev, "report")
	return id
}

// StartFresh opens a new session in a new tab even if the stage has a session to continue.
func (a *App) StartFresh(ctx context.Context, taskRef, suffix string) (RunStarted, error) {
	return a.startAgent(ctx, taskRef, suffix, startFresh, "")
}

type startMode int

const (
	startContinue startMode = iota // continue the stage session if there is one, else start a new one
	startFresh
	startAttach // take over an open session without sending it a brief
)

// AttachAgent takes over a live stage session I already drive, without a new brief. The agent gets one line
// saying which stage it now runs, otherwise it keeps its old plan (e.g. opens a PR).
func (a *App) AttachAgent(ctx context.Context, taskRef, suffix string) (RunStarted, error) {
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return RunStarted{}, errNoRuntime
	}
	var s store.Subtask
	var st model.Stage
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		if _, s, err = a.taskSub(tx, taskRef, suffix); err == nil {
			st, _ = a.cfg.Routes[s.Route].Stage(s.Stage)
		}
		return err
	}); err != nil {
		return RunStarted{}, err
	}
	if _, live := a.previousTab(ctx, s, st, 0, s.Worktree); !live {
		return RunStarted{}, usage("stage %s has no open agent session — start the agent: tq run %s/%s", s.Stage, taskRef, suffix)
	}
	return a.startAgent(ctx, taskRef, suffix, startAttach, "")
}

// decision is what I told the agent to do, added to its brief or to the message in its live session.
func (a *App) startAgent(ctx context.Context, taskRef, suffix string, mode startMode, decision string) (RunStarted, error) {
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return RunStarted{}, errNoRuntime
	}
	var c claim
	if err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, s, err := a.taskSub(tx, taskRef, suffix)
		if err != nil {
			return err
		}
		c, err = a.claimRun(tx, t, s)
		return err
	}); err != nil {
		return RunStarted{}, err
	}
	return a.launch(ctx, c, mode, decision)
}

// claim is a run inserted before its tab opens: the pipeline claims runs in its own transaction, so a
// concurrent pass already counts them.
type claim struct {
	t   store.Task
	s   store.Subtask
	st  model.Stage
	run store.Run
}

func (a *App) claimRun(tx *store.Tx, t store.Task, s store.Subtask) (claim, error) {
	st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
	switch {
	case s.Status != model.SubActive:
		return claim{}, usage("subtask %s/%s is not active", t.Key(), s.Suffix)
	case st.Handler != model.HandlerAgent:
		return claim{}, usage("stage %s is not handled by an agent", s.Stage)
	case len(a.cfg.AgentFor(t.Profile, st)) == 0:
		return claim{}, usage("profile %s has no agent command (agent)", t.Profile)
	case st.InWorktree() && s.Repo == "" && s.Worktree == "":
		return claim{}, usage("subtask %s/%s has no repository: tq sub update %s/%s --repo <path to clone>", t.Key(), s.Suffix, t.Key(), s.Suffix)
	}
	if _, err := tx.ActiveRun(s.ID); err == nil {
		return claim{}, usage("the agent of subtask %s/%s is already running", t.Key(), s.Suffix)
	}
	mode := model.RunTab
	if st.Background {
		mode = model.RunBackground
	}
	run, err := tx.InsertRun(store.Run{SubID: s.ID, Stage: s.Stage, Mode: mode, Agent: strings.Join(a.cfg.AgentFor(t.Profile, st), " ")})
	return claim{t, s, st, run}, err
}

func (a *App) launch(ctx context.Context, c claim, mode startMode, decision string) (RunStarted, error) {
	var out RunStarted
	var err error
	t, s, st, run := c.t, c.s, c.st, c.run
	fail := func(err error) (RunStarted, error) { return out, a.failStart(ctx, t, s, run.ID, err) }

	branch := branchName(t, s)
	folder := s.Worktree
	if st.InTaskDir() {
		if folder, err = a.taskDir(ctx, t.ID); err != nil {
			return fail(err)
		}
	} else if st.InWorktree() && folder == "" {
		if folder, err = a.git().Worktree(ctx, config.Expand(s.Repo), config.Expand(a.cfg.WorktreesDir), branch); err != nil {
			return fail(err)
		}
	}
	if folder == "" {
		folder = config.Expand(s.Repo)
	}
	if folder == "" {
		folder = a.Runtime.RunsDir
	}

	// Claude keeps a worktree's trust under its main repository and does not inherit it from a parent
	// directory: mark both, so a clone opened in Claude for the first time does not stop the agent.
	repo := config.Expand(s.Repo)
	if !st.Background && agents.IsClaude(a.cfg.AgentFor(t.Profile, st)) && (a.repoTrusted(ctx, s.Repo) || a.claudeTrusts(repo)) {
		for _, d := range slices.Compact([]string{folder, repo}) {
			if d == "" {
				continue
			}
			if err := a.trustFolder(d); err != nil {
				return fail(i18n.Errorf("mark %s as trusted: %w", d, err))
			}
		}
	}
	brief, err := a.brief(ctx, t, s, st, run.ID, folder, branch)
	if err != nil {
		return fail(err)
	}
	said := ""
	if decision != "" {
		said = "\n\n" + i18n.T("The human's decision: %s", decision)
		brief += said
	}
	if err := os.MkdirAll(a.Runtime.RunsDir, 0o755); err != nil {
		return fail(err)
	}
	briefPath := filepath.Join(a.Runtime.RunsDir, fmt.Sprintf("%d.md", run.ID))
	if err := os.WriteFile(briefPath, []byte(brief), 0o644); err != nil {
		return fail(err)
	}
	var h agents.Handle
	var prev store.Run
	var live bool
	if mode != startFresh {
		prev, live = a.previousTab(ctx, s, st, run.ID, folder)
	}
	session := prev.Session
	if live {
		// The session remembers everything, so send only what changed; the full brief is in the file.
		text := a.continueText(ctx, t, s, st, briefPath)
		if mode == startAttach {
			text = attachText(t, s, st, a.skillRef(t.Profile, a.cfg.SkillFor(t.Profile, st)), briefPath)
		}
		if err := a.Runtime.Exec.Send(ctx, prev.Terminal, text+said); err != nil {
			return fail(err)
		}
		h = agents.Handle{Terminal: prev.Terminal}
	} else {
		// The whole brief goes as the first message so it is visible in the session; the file is a copy.
		if h, session, err = a.openTab(ctx, t, s, st, folder, prev.Session, brief); err != nil {
			return fail(err)
		}
	}

	err = a.store.Write(ctx, func(tx *store.Tx) error {
		// A slow start let the watcher drop the run as tabless; the tab is open now, so the run goes on.
		if cur, err := tx.RunByID(run.ID); err == nil && cur.Status == model.RunLost {
			if err := tx.ReviveRun(run.ID); err != nil {
				return err
			}
			if _, err := tx.CloseRequests(t.ID, &s.ID, model.ReqStalled); err != nil {
				return err
			}
		}
		if err := bindRun(tx, s, run.ID, h, session); err != nil {
			return err
		}
		wt := s.Worktree
		if st.InWorktree() {
			wt, s.Branch = folder, branch
		}
		if err := tx.UpdateSubWorkspace(s.ID, s.Branch, wt, model.PhaseRunning); err != nil {
			return err
		}
		ev := "agent.started"
		if mode == startAttach {
			ev = "agent.attached"
		}
		if err := tx.AddEvent(t.ID, &s.ID, a.Actor, ev, payload(map[string]any{
			"run": run.ID, "terminal": h.Terminal, "stage": s.Stage, "folder": folder,
		})); err != nil {
			return err
		}
		out.Task, err = a.taskView(tx, t)
		return err
	})
	out.Suffix, out.Run, out.Terminal, out.Brief = s.Suffix, run.ID, h.Terminal, briefPath
	if st.InWorktree() {
		out.Worktree = folder
	}
	return out, err
}

// brief is the stage agent's assignment: its own part in full, the task context as pointers to it.
func (a *App) brief(ctx context.Context, t store.Task, s store.Subtask, st model.Stage, runID int64, folder, branch string) (string, error) {
	var b strings.Builder
	var v TaskView
	var runs []store.Run
	var others string
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		if v, err = a.taskView(tx, t); err != nil {
			return err
		}
		if s.Final {
			subs, err := tx.Subs(t.ID)
			if err != nil {
				return err
			}
			if others, err = a.subResults(tx, v, subs, s.ID); err != nil {
				return err
			}
		}
		runs, err = tx.SubRuns(s.ID)
		return err
	}); err != nil {
		return "", err
	}
	var me SubView
	for _, x := range v.Subtasks {
		if x.Suffix == s.Suffix {
			me = x
		}
	}

	fmt.Fprintf(&b, "# %s/%s · %s\n\n", t.Key(), s.Suffix, stageTitle(st))
	b.WriteString(i18n.T("You are the agent of stage %s", st.Name))
	if skill := a.cfg.SkillFor(t.Profile, st); skill != "" {
		b.WriteString(i18n.T(", work by the skill %s", a.skillRef(t.Profile, skill)))
	}
	if lang := a.cfg.AgentLanguage; lang != "" {
		b.WriteString(i18n.T(", write in this language: %s", lang))
	}
	b.WriteString(".\n")
	if st.Prompt != "" {
		if extra, err := os.ReadFile(config.Expand(st.Prompt)); err == nil {
			b.WriteString("\n" + strings.TrimSpace(string(extra)) + "\n")
		}
	}

	fmt.Fprintf(&b, "\n## %s\n\n%s\n", i18n.T("What to do"), s.Title)
	if s.Note != "" {
		fmt.Fprintf(&b, "\n%s\n", s.Note)
	} else {
		a.writeTicket(ctx, &b, t) // without a subtask note the gist comes from the ticket
	}

	key := t.Key()
	if key != t.LocalKey {
		key += " (" + t.LocalKey + ")"
	}
	fmt.Fprintf(&b, "\n## %s\n\n%s\n", i18n.T("Parent task"),
		i18n.T("This is subtask `%s` of task %s \"%s\" on the tq board — subtasks in total: %d.", s.Suffix, key, t.Title, len(v.Subtasks)))
	b.WriteString(i18n.T("Other subtasks, their stages and dependencies, the checklist: `tq show %s`", t.Key()))
	if t.Ticket != "" {
		b.WriteString(i18n.T("; ticket %s if context is missing", t.Ticket))
	}
	b.WriteString(i18n.T(". Do not do other subtasks.") + "\n")
	if v.Pipeline != nil {
		b.WriteString("\n" + pipelineNote() + "\n")
	}

	head := false
	for _, r := range runs {
		if r.Status != model.RunSucceeded || r.Summary == "" || r.Stage == s.Stage {
			continue
		}
		if !head {
			fmt.Fprintf(&b, "\n## %s\n\n", i18n.T("Results of previous stages"))
			head = true
		}
		fmt.Fprintf(&b, "- %s: %s\n", r.Stage, r.Summary)
	}
	if s.Final {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n\n%s", i18n.T("The other subtasks"),
			i18n.T("This is the final subtask: it starts once the others are done. Check that together they do what the task asked, sum up the results and say what is left."), others)
	}
	if st.Requires == model.RequiresCheck || st.Observes() {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", i18n.T("What to check after the release"), s.CheckText)
		if s.DeployedAt != nil {
			fmt.Fprintf(&b, "\n%s\n", i18n.T("Release deployed: %s.", s.DeployedAt.Local().Format("02.01.2006 15:04")))
		}
	}

	fmt.Fprintf(&b, "\n## %s\n\n", i18n.T("Where things are"))
	if dir, err := a.taskDir(ctx, t.ID); err == nil {
		b.WriteString("- " + i18n.T("Task folder `%s` — for artifacts that must outlive the worktree: notes, exports, logs.", dir) + "\n")
	}
	if st.InTaskDir() {
		b.WriteString("- " + i18n.T("You work in the task folder, there is no repository at this stage.") + "\n")
	} else if st.InWorktree() {
		b.WriteString("- " + i18n.T("Working directory `%s`, branch `%s` — do not rename it: the board finds the PR by it.", folder, branch) + "\n")
		if len(me.Worktrees) > 1 {
			b.WriteString("- " + i18n.T("Other repositories of the subtask, same branch: `%s`.", strings.Join(me.Worktrees[1:], "`, `")) + "\n")
		}
	}
	for _, p := range me.PRs {
		fmt.Fprintf(&b, "- PR: %s (%s).\n", p.URL, p.State)
	}
	for _, d := range me.Deps {
		state := i18n.T("not yet")
		if d.Satisfied {
			state = i18n.T("ready")
		}
		b.WriteString("- " + i18n.T("Depends on `%s` (until %s): %s.", d.On, d.Until, state) + "\n")
	}

	how := i18n.T("From the working directory (outside it, with `--run %d`):", runID)
	if st.InTaskDir() {
		how = i18n.T("With `--run %d`: the task folder is shared by all its subtasks.", runID)
	}
	fmt.Fprintf(&b, "\n## %s\n\n%s\n", i18n.T("How to report"), how)
	for _, o := range st.Outcomes() {
		b.WriteString("- " + i18n.T("`tq report %s \"summary\"` — %s.", o, o.Hint()) + "\n")
	}
	b.WriteString("- " + i18n.T("`tq link pr <link>` — opened a PR.") + "\n")
	if st.Background {
		b.WriteString("- " + i18n.T("`tq ask \"question\"` — a human's answer is needed.") + "\n")
	} else {
		b.WriteString("- " + i18n.T("Questions go right here in the chat.") + "\n")
	}
	return b.String(), nil
}

func (a *App) writeTicket(ctx context.Context, b *strings.Builder, t store.Task) {
	if t.Ticket == "" || a.Runtime.TicketIssue == nil {
		return
	}
	if summary, desc, err := a.Runtime.TicketIssue(ctx, t.Ticket); err == nil {
		fmt.Fprintf(b, "\n## %s\n\n%s\n\n%s\n", i18n.T("Ticket %s: %s", t.Ticket, summary), clip(desc, ticketInBrief),
			i18n.T("Need more? Read ticket %s in the tracker: comments, links, related documents.", t.Ticket))
	} else {
		fmt.Fprintf(b, "\n## %s\n\n%s\n", i18n.T("Ticket %s", t.Ticket), i18n.T("The description did not load (%v) — read the ticket yourself.", err))
	}
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "\n…(" + i18n.T("truncated") + ")"
}

// withRegistry: the agent calls tq from its own terminal and must reach the same registry (demo, tests).
func withRegistry(argv []string) []string {
	env := config.RegistryEnv()
	if len(env) == 0 {
		return argv
	}
	return append(append([]string{"env"}, env...), argv...)
}

// launchArgv is the agent command: tq registry, Remote Control (if rcName is set), the Claude session
// (resume or new), and addDirs Claude may access without asking for permission.
func (a *App) launchArgv(argv []string, t store.Task, rcName, resume string, background bool, addDirs ...string) ([]string, string) {
	session := ""
	if agents.IsClaude(argv) {
		for _, d := range addDirs {
			argv = agents.ClaudeArgs(argv, "--add-dir", d)
		}
	}
	if agents.IsClaude(argv) && !background {
		if resume != "" {
			session, argv = resume, agents.ClaudeArgs(argv, "--resume", resume)
		} else {
			session = newSessionID()
			argv = agents.ClaudeArgs(argv, "--session-id", session)
		}
		if a.cfg.Profiles[t.Profile].RemoteControl && rcName != "" {
			argv = agents.ClaudeArgs(argv, "--remote-control", rcName)
		}
	}
	return withRegistry(argv), session
}

// spaceName: one workspace per subtask, named by key and title start; its tabs are per stage.
func spaceName(t store.Task, s store.Subtask) string {
	return fmt.Sprintf("%s-%s · %s", t.Key(), s.Suffix, shorten(s.Title, spaceTitle))
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndex(cut, " "); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.:;—-") + "…"
}

func (a *App) repoTrusted(ctx context.Context, repo string) bool {
	ok := false
	a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		ok, err = tx.RepoTrusted(repo)
		return err
	})
	return ok
}

// previousTab is the tab whose session the stage continues: the continue stage's or its own previous one
// (back for rework); a one-off agent is always fresh. live means the tab is still open.
func (a *App) previousTab(ctx context.Context, s store.Subtask, st model.Stage, runID int64, folder string) (store.Run, bool) {
	// A session is resumed only from the folder it ran in; the task folder is the same for the whole task.
	here := st.InTaskDir() || (s.Worktree != "" && s.Worktree == folder)
	if st.Background || !here || (st.Continue == "" && a.oneOff(s.Route, st)) {
		return store.Run{}, false
	}
	route := a.cfg.Routes[s.Route]
	prev := a.lastTabRun(ctx, s.ID, runID, func(r store.Run) bool { return route.Session(r.Stage) == route.Session(st.Name) })
	return prev, prev.Terminal != "" && a.terminalLive(ctx, prev.Terminal)
}

func (a *App) lastTabRun(ctx context.Context, subID, except int64, match func(store.Run) bool) store.Run {
	var prev store.Run
	a.store.Read(ctx, func(tx *store.Tx) error {
		runs, err := tx.SubRuns(subID)
		for _, r := range runs {
			if r.ID != except && resumable(r) && match(r) {
				prev = r
			}
		}
		return err
	})
	return prev
}

// resumable: the run's session can be continued. A tab closed without a report (lost) was abandoned.
func resumable(r store.Run) bool {
	return r.Mode == model.RunTab && r.Terminal != "" && r.Status != model.RunLost
}

func newSessionID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// openTab starts the stage agent in a new tab of the subtask workspace (or in the background), continuing
// session resume if the agent supports it. task is the first message to the agent.
func (a *App) openTab(ctx context.Context, t store.Task, s store.Subtask, st model.Stage, folder, resume, task string) (agents.Handle, string, error) {
	rc := t.Key() + "-" + s.Suffix
	if a.oneOff(s.Route, st) {
		rc = "" // a one-off agent (reviewer) needs no Remote Control: it reports and closes
	}
	var dirs []string
	agent := a.cfg.AgentFor(t.Profile, st)
	if dir, err := a.taskDir(ctx, t.ID); err == nil {
		// Claude asks at launch about every untrusted --add-dir; tq created the task folder, so it trusts it.
		if agents.IsClaude(agent) {
			if err := a.trustFolder(dir); err != nil {
				return agents.Handle{}, "", i18n.Errorf("mark %s as trusted: %w", dir, err)
			}
		}
		if dir != folder {
			dirs = append(dirs, dir)
		}
	}
	argv, session := a.launchArgv(agent, t, rc, resume, st.Background, dirs...)
	h, err := a.Runtime.Exec.Start(ctx, agents.Spec{
		Name: spaceName(t, s), Space: s.Space, Tab: stageTitle(st), Folder: folder,
		Argv: argv, Task: task, Background: st.Background, Session: session,
	})
	return h, session, err
}

func bindRun(tx *store.Tx, s store.Subtask, runID int64, h agents.Handle, session string) error {
	if err := tx.SetRunTerminal(runID, h.Terminal); err != nil {
		return err
	}
	if err := tx.SetRunSession(runID, session); err != nil {
		return err
	}
	if h.Space != "" && h.Space != s.Space {
		return tx.SetSubSpace(s.ID, h.Space)
	}
	return nil
}

// failStart records that the agent did not start, in its own write so the caller's rollback does not erase it.
func (a *App) failStart(ctx context.Context, t store.Task, s store.Subtask, runID int64, cause error) error {
	a.store.Write(ctx, func(tx *store.Tx) error {
		if err := tx.FinishRun(runID, model.RunFailed, model.OutcomeStartFailed, cause.Error()); err != nil {
			return err
		}
		return tx.AddEvent(t.ID, &s.ID, a.Actor, "agent.start_failed", payload(map[string]any{"run": runID, "error": cause.Error()}))
	})
	return cause
}

func (a *App) insertRun(ctx context.Context, subID int64, stage, agent string) (store.Run, error) {
	var run store.Run
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		var err error
		run, err = tx.InsertRun(store.Run{SubID: subID, Stage: stage, Mode: model.RunTab, Agent: agent})
		return err
	})
	return run, err
}

func attachText(t store.Task, s store.Subtask, st model.Stage, skill, briefPath string) string {
	text := i18n.T("tq now tracks this session as stage %s of subtask %s/%s: continue the current work", stageTitle(st), t.Key(), s.Suffix)
	if skill != "" {
		text += i18n.T(" following the skill %s", skill)
	}
	return text + i18n.T(". When the stage is done, run tq report. The stage brief, if needed: %s", briefPath)
}

func (a *App) continueText(ctx context.Context, t store.Task, s store.Subtask, st model.Stage, briefPath string) string {
	var b strings.Builder
	b.WriteString(i18n.T("New stage of subtask %s/%s: %s.", t.Key(), s.Suffix, stageTitle(st)))
	var last store.Run
	piped := false
	a.store.Read(ctx, func(tx *store.Tx) error {
		pl, err := tx.PipelineOf(t.ID)
		piped = err == nil && pl.On()
		runs, err := tx.SubRuns(s.ID)
		for _, r := range runs {
			if r.Summary != "" && r.Outcome != model.OutcomeStartFailed {
				last = r
			}
		}
		return err
	})
	if last.Summary != "" {
		b.WriteString(" " + i18n.T("Result of stage %s: %s", last.Stage, last.Summary))
	}
	if skill := a.cfg.SkillFor(t.Profile, st); skill != "" {
		b.WriteString("\n" + i18n.T("Work by the skill %s.", a.skillRef(t.Profile, skill)))
	}
	if piped {
		b.WriteString("\n" + pipelineNote())
	}
	b.WriteString(" " + i18n.T("When you finish, run tq report. The full stage brief: %s", briefPath))
	return b.String()
}

// pipelineNote: in a pipeline run nobody waits at the tab to say "ok", so the agent stops only where it must.
func pipelineNote() string {
	return i18n.T("The task runs in a pipeline: do not wait for my \"ok\" on the plan — go on by yourself. Ask and wait only if something is disputable: a fork the note and the ticket do not decide, a risky or irreversible step, a change beyond the task.")
}

// skillRef names the skill for an agent message together with its addons from the config.
func (a *App) skillRef(profile, skill string) string {
	if skill == "" {
		return ""
	}
	q := func(s string) string { return "`" + s + "`" }
	ref := q(skill)
	if name, section, ok := strings.Cut(skill, "/"); ok {
		ref = q(name) + i18n.T(" (section %s)", q("references/"+section+".md"))
	}
	if addons := a.cfg.SkillAddonsFor(profile, skill); len(addons) > 0 {
		ref += i18n.T(" and its addons %s (load them too; where they differ from it, the addons win)",
			strings.Join(mapSlice(addons, q), ", "))
	}
	return ref
}

func stageTitle(st model.Stage) string {
	if st.Title != "" {
		return st.Title
	}
	return st.Name
}

const (
	ticketInBrief = 6000 // ticket description characters in a brief; beyond that the agent reads the ticket itself
	spaceTitle    = 40   // subtask title characters in the workspace name
)

// untrackedAgent is a live agent tab in the subtask worktree that tq did not start. tq runs reviewer and
// observer tabs itself, so such a tab is the author's session.
func (a *App) untrackedAgent(ctx context.Context, s store.Subtask) string {
	byDir, err := a.Runtime.Exec.Agents(ctx)
	terms := byDir[s.Worktree]
	if err != nil || len(terms) == 0 {
		return ""
	}
	known := map[string]bool{}
	a.store.Read(ctx, func(tx *store.Tx) error {
		runs, err := tx.SubRuns(s.ID)
		for _, r := range runs {
			known[r.Terminal] = true
		}
		return err
	})
	for _, term := range terms {
		if !known[term] {
			return term
		}
	}
	return ""
}
