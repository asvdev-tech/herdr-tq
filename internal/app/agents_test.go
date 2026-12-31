package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// image: Dev has no continue, yet a return from review must still go to the previous session.
func TestAgentLifecycle(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"feature-service", "feature-chart", "image"} {
		t.Run(route, func(t *testing.T) { agentLifecycle(t, route) })
	}
}

func agentLifecycle(t *testing.T, route string) {
	h := newHarness(t)
	for name, p := range h.a.cfg.Profiles {
		p.RemoteControl = true
		h.a.cfg.Profiles[name] = p
	}
	h.a.Runtime.TicketIssue = func(context.Context, string) (string, string, error) {
		return "Do X", "Ticket details", nil
	}
	s := h.sub("PROJ-7", SubSpec{Title: "API", Route: route, Skip: skipResearch(route)})
	s.move("Dev")

	dev := s.start()
	if dev.Worktree != filepath.Join(h.a.cfg.WorktreesDir, "backend", "PROJ-7-a") || dev.Terminal != "t1" {
		t.Fatalf("start: %+v", dev.RunStarted)
	}
	if h.fx.started[0].Folder != dev.Worktree {
		t.Errorf("the agent runs in its own worktree: %+v", h.fx.started[0])
	}
	h.golden("lifecycle/"+route+"/dev-brief.md", string(must(os.ReadFile(dev.Brief))(t)))
	h.golden("lifecycle/"+route+"/dev-task.md", h.fx.started[0].Task)
	if _, err := h.a.StartAgent(h.ctx, "PROJ-7", "a"); err == nil {
		t.Error("a second agent on the same subtask")
	}
	if p := s.view().Phase; p != "running" {
		t.Fatalf("phase: %s", p)
	}

	// The agent works from its worktree: tq finds the run by directory.
	inner := &agentH{h, RunStarted{Worktree: filepath.Join(dev.Worktree, "internal")}}
	inner.linkPR("https://bitbucket.example.com/projects/PROJ/repos/backend/pull-requests/12")
	must(h.a.Resolve(h.ctx, inner.ask("What timeout should I set?"), "30 seconds"))(t)
	if msgs := h.sent("t1"); len(msgs) != 1 || !strings.Contains(msgs[0], "30 seconds") {
		t.Fatalf("the answer did not reach the agent: %v", h.fx.sent)
	}

	// Pipeline: Dev → fresh reviewer → rework in the same Dev session → Test and Open PR in it too.
	report := func(outcome model.Outcome, summary, wantTo, wantTerm string) {
		t.Helper()
		if rep := dev.report(outcome, summary); rep.To != wantTo || rep.Terminal != wantTerm {
			t.Fatalf("%s %q: moved to %q in tab %q, want %q and %q", outcome, summary, rep.To, rep.Terminal, wantTo, wantTerm)
		}
	}
	report("success", "code ready", "Self-review", "t2")
	review := h.fx.started[1]
	if !slices.Contains(review.Argv, "--session-id") || slices.Contains(review.Argv, "--resume") {
		t.Fatalf("the reviewer gets a fresh session: %v", review.Argv)
	}
	if !slices.Contains(h.fx.started[0].Argv, "--remote-control") || slices.Contains(review.Argv, "--remote-control") {
		t.Fatalf("Remote Control belongs to Dev, not the reviewer:\n%v\n%v", h.fx.started[0].Argv, review.Argv)
	}
	h.golden("lifecycle/"+route+"/review-task.md", review.Task)
	report("changes", "no timeout test", "Dev", "t1")
	h.golden("lifecycle/"+route+"/review-changes.md", h.last("t1"))
	report("success", "test added", "Self-review", "t3")
	report("pass", "no comments", "Test", "t1")
	report("success", "ran it locally", "Open PR", "t1")
	report("success", "PR opened", "Review", "")
	if prs := s.view().PRs; len(prs) != 1 || prs[0].Number != 12 {
		t.Fatalf("PR from the agent: %+v", prs)
	}
	if _, err := h.a.Report(h.ctx, dev.Run, "", "success", "once more", ""); err == nil {
		t.Error("report on a finished run")
	}
}

func skipResearch(route string) []string {
	if strings.HasPrefix(route, "feature-") {
		return []string{"Research"}
	}
	return nil
}

func sessionID(t *testing.T, argv []string) string {
	t.Helper()
	if i := slices.Index(argv, "--session-id"); i >= 0 && i+1 < len(argv) {
		return argv[i+1]
	}
	t.Fatalf("no --session-id: %v", argv)
	return ""
}

func resumes(argv []string, id string) bool {
	i := slices.Index(argv, "--resume")
	return i >= 0 && i+1 < len(argv) && argv[i+1] == id
}

// autoReview is a PR of subtask "a" with a finished automated review of head.
func autoReview(head string, findings int) PRFact {
	return PRFact{Sub: "a", Repo: "PROJ/x", Number: 3, URL: "u", State: "open", Head: head + "ff", CI: "ok",
		AutoReviewDone: true, AutoReviewCommit: head, AutoReviewFindings: findings}
}

func failedCI(head string) PRFact {
	return PRFact{Sub: "a", Repo: "PROJ/x", Number: 3, URL: "https://bitbucket.example.com/projects/PROJ/repos/x/pull-requests/3",
		State: "open", Head: head, CI: "failed", FailedBuilds: []Build{{Name: "x / run-test #9", URL: "https://ci.example.com/b/9"}}}
}

// inReview is a quick-route subtask in Review with an open PR; the Dev agent that wrote the code is alive.
func (h *harness) inReview(key string) (*subH, *agentH) {
	h.Helper()
	s := h.inDev(key, SubSpec{Route: "quick"})
	dev := s.start()
	dev.openPR("3")
	return s, dev
}

// Observation continues the Dev session: the brief goes to its open tab, which stays open on degraded.
func TestObserveInDevSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-8", SubSpec{Skip: []string{"Research"}})
	dev := s.start()
	dev.report("success", "code ready")
	s.move("Merged", "PR merged by hand")
	h.release("PROJ-8", ReleaseFact{Sub: "a", Started: true, Deployed: true, Version: "v1"})
	h.watch()
	h.golden("observe-message.md", h.last(dev.Terminal))
	run := s.view().Run
	if run.Stage != "Observation" || run.Terminal != dev.Terminal {
		t.Fatalf("the observation run is bound to the Dev tab: %+v", run)
	}
	brief := must(os.ReadFile(filepath.Join(h.a.Runtime.RunsDir, strconv.FormatInt(run.ID, 10)+".md")))(t)
	h.golden("observe-brief.md", string(brief))

	(&agentH{h, RunStarted{Run: run.ID}}).report("degraded", "error rate doubled")
	if k := h.requests("PROJ-8"); len(k) == 0 || k[len(k)-1] != "degradation" || len(h.fx.closed) != 0 {
		t.Fatalf("degradation is a request and the tab stays: %v %v", k, h.fx.closed)
	}
}

func TestWatchAgents(t *testing.T) {
	t.Parallel()
	fx := &stateExec{}
	h := newHarness(t, fx)
	s := h.sub("PROJ-9", SubSpec{Repo: h.repo()})
	s.move("Merged")
	h.release("PROJ-9", ReleaseFact{Sub: "a", Started: true, Deployed: true, Version: "v1"})

	// After the rollout the observation agent starts by itself.
	fx.state = agents.State{Live: true, State: "working"}
	h.watch()
	if n, _ := h.started(); n != 1 {
		t.Fatalf("the observation agent did not start: %d", n)
	}
	fx.state = agents.State{Live: true, State: "blocked", Kind: "permission", Msg: "trust this folder"}
	h.watch()
	h.watch()
	if k := h.requests("PROJ-9"); !slices.Equal(k, []string{"agent_blocked"}) {
		t.Fatalf("stuck on a dialog: %v", k)
	}
	fx.state = agents.State{Live: true, State: "working"}
	h.watch()
	if k := h.requests("PROJ-9"); len(k) != 0 {
		t.Fatalf("the agent works again, the request must close: %v", k)
	}
	fx.state = agents.State{Live: false}
	h.watch()
	if k := h.requests("PROJ-9"); !slices.Equal(k, []string{"stalled"}) {
		t.Fatalf("exited without a report: %v", k)
	}
	if p := s.view().Phase; p != "failed" {
		t.Fatalf("phase after exit: %s", p)
	}
	if n, _ := h.started(); n != 1 {
		t.Fatalf("a failed agent is not restarted automatically: %d", n)
	}
}

// An agent in the task folder stuck on the trust dialog: the hint has no --repo, there is no repository.
func TestTrustHintWithoutRepo(t *testing.T) {
	t.Parallel()
	fx := &stateExec{}
	h := newHarness(t, fx)
	s := h.sub("PROJ-82", SubSpec{Route: "notes"})
	s.move("Draft")
	s.start()
	fx.state = agents.State{Live: true, State: "blocked", Kind: "permission", Msg: "trust this folder"}
	h.watch()
	if reqs := h.show("PROJ-82").Requests; len(reqs) != 1 || strings.Contains(reqs[0].Text, "--repo") || !strings.Contains(reqs[0].Text, "trust") {
		t.Fatalf("confirm trust in the tab, no tq sub update: %+v", reqs)
	}
}

func TestWakeOnReviewFindings(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-10", SubSpec{Route: "quick"})
	dev := s.start()
	dev.report("success", "code ready")
	if _, err := h.a.Report(h.ctx, 0, dev.Worktree, "success", "done", ""); err == nil {
		t.Fatal("success without a PR must not move to Review")
	}
	dev.linkPR("https://bitbucket.example.com/projects/P/repos/r/pull-requests/7")
	dev.report("success", "PR opened")

	h.prs("PROJ-10", autoReview("abc1234", 2))
	if msgs := h.sent(dev.Terminal); len(msgs) != 2 {
		t.Fatalf("the dev agent was not woken: %v", h.fx.sent)
	}
	h.golden("wake-review.md", h.last(dev.Terminal))
	// The woken agent asks and reports, but the subtask stays in Review until the merge.
	dev.ask("Fix both comments?")
	if rep := dev.report("success", "comments fixed"); rep.To != "" || s.view().Stage != "Review" {
		t.Fatalf("a review report must not move the stage: %+v", rep)
	}
	if len(h.fx.closed) != 0 {
		t.Fatalf("the woken author session tab stays open after the report: %v", h.fx.closed)
	}

	h.prs("PROJ-10", autoReview("def5678", 0))
	if k := h.requests("PROJ-10"); len(k) != 2 || k[1] != "merge_ready" {
		t.Fatalf("after a clean review, want merge_ready: %v", k)
	}
}

func TestTrustedRepoMarksWorktree(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	claude := filepath.Join(t.TempDir(), ".claude.json")
	must0(os.WriteFile(claude, []byte(`{"projects":{}}`), 0o600))(t)
	h.a.trustFolder = func(folder string) error { return agents.TrustIn(claude, folder) }
	h.a.claudeTrusts = func(folder string) bool { return agents.TrustedIn(claude, folder) }
	trusted := func(path string) bool {
		var cfg struct {
			Projects map[string]struct{ HasTrustDialogAccepted bool }
		}
		must0(json.Unmarshal(must(os.ReadFile(claude))(t), &cfg))(t)
		return cfg.Projects[path].HasTrustDialogAccepted
	}
	a := h.sub("PROJ-11", SubSpec{Suffix: "a", Skip: []string{"Research"}})
	b := h.sub("PROJ-11", SubSpec{Suffix: "b", Skip: []string{"Research"}})
	a.move("Dev")
	b.move("Dev")
	if trusted(a.start().Worktree) {
		t.Fatal("without --trust tq must not touch Claude trust")
	}
	if dir := must(h.a.TaskDir(h.ctx, "PROJ-11"))(t); !trusted(dir) {
		t.Fatal("the task folder goes to the stage agent as --add-dir: tq created it, so Claude must not ask")
	}
	must(h.a.UpdateSub(h.ctx, "PROJ-11", "b", SubPatch{Repo: new(h.repo()), Trust: true}))(t)
	if !trusted(b.start().Worktree) {
		t.Fatal("a worktree of a trusted repository must become trusted for Claude")
	}
	// The person trusted the clone's parent in Claude itself: its worktrees are trusted without --trust.
	c := h.sub("PROJ-11", SubSpec{Suffix: "c", Skip: []string{"Research"}})
	c.move("Dev")
	repo := h.repo()
	must0(agents.TrustIn(claude, filepath.Dir(repo)))(t)
	must(h.a.UpdateSub(h.ctx, "PROJ-11", "c", SubPatch{Repo: new(repo)}))(t)
	if !trusted(c.start().Worktree) || !trusted(repo) {
		t.Fatal("a worktree of a clone Claude already trusts, and the clone itself, must become trusted")
	}
}

func TestResearchRouteEndsWithMyAcceptance(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-12", SubSpec{Suffix: "r", Title: "Why p99 grows", Route: "research", Repo: h.repo()})
	s.move("Research")
	rep := s.start().report("success", "the client retry is to blame; RESEARCH.md")
	if rep.To != "Accept" || len(rep.Task.Requests) != 1 || rep.Task.Requests[0].Kind != "result" {
		t.Fatalf("the research result must wait for my acceptance: %+v", rep)
	}
	if len(h.fx.closed) > 0 {
		t.Fatalf("the tab with a result I accept stays open for questions: closed %v", h.fx.closed)
	}
	must(h.a.Resolve(h.ctx, rep.Task.Requests[0].ID, ""))(t)
	if st := s.view().Stage; st != "Done" {
		t.Fatalf("an accepted result closes the subtask: %s", st)
	}
}

func TestBriefCarriesEarlierStageResults(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-13", SubSpec{Repo: h.repo()})
	s.move("Research")
	research := s.start()
	dev := research.report("success", "the cache package already has a cache")
	if n, _ := h.started(); n != 1 || dev.Terminal != research.Terminal {
		t.Fatalf("Dev with session=continue continues the live Research session: runs %d, tab %s", n, dev.Terminal)
	}
	if sent := h.sent(research.Terminal); len(sent) != 1 {
		t.Fatalf("the session gets one Dev brief: %v", sent)
	}
	h.golden("research-to-dev.md", h.last(research.Terminal))
}

func TestQuestionClosesWhenAgentResumes(t *testing.T) {
	t.Parallel()
	fx := &stateExec{}
	h := newHarness(t, fx)
	h.inDev("PROJ-14", SubSpec{Skip: []string{"Research"}}).start().ask("What timeout should I set?")

	fx.state = agents.State{Live: true, State: "idle", Since: time.Now().Add(-20 * time.Minute)}
	h.watch()
	if k := h.requests("PROJ-14"); len(k) != 1 {
		t.Fatalf("the agent waits for an answer: the question is open, no duplicate quiet request: %v", k)
	}
	fx.state = agents.State{Live: true, State: "working", Since: time.Now().Add(time.Second)}
	h.watch()
	if k := h.requests("PROJ-14"); len(k) != 0 {
		t.Fatalf("answered in the tab, the question must close: %v", k)
	}
}

func TestContinueFallsBackToNewAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &deadExec{})
	s := h.sub("PROJ-15", SubSpec{Repo: h.repo()})
	s.move("Research")
	research := s.start()
	research.report("success", "result")
	n, dev := h.started()
	if n != 2 || dev.Folder != research.Worktree {
		t.Fatalf("the Research session is closed, so a new agent in the same worktree: %+v", h.fx.started)
	}
	if !resumes(dev.Argv, sessionID(t, h.fx.started[0].Argv)) {
		t.Fatalf("the tab was closed, Claude continues the same session:\n%v\n%v", h.fx.started[0].Argv, dev.Argv)
	}
}

func TestReviewFindingsWithClosedTabResumeAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &deadExec{})
	_, dev := h.inReview("PROJ-16")
	h.prs("PROJ-16", autoReview("abc1234", 1))
	n, again := h.started()
	if len(h.fx.sent) != 0 || n != 3 {
		t.Fatalf("the tab is closed: restart the agent instead of writing to a dead tab: sent %v, runs %d", h.fx.sent, n)
	}
	if again.Folder != dev.Worktree || !resumes(again.Argv, sessionID(t, h.fx.started[0].Argv)) {
		t.Fatalf("Claude continues the previous session in the same worktree: %+v", again)
	}
	h.golden("resume-for-review.md", again.Task)
	if k := h.requests("PROJ-16"); len(k) != 0 {
		t.Fatalf("the agent is started, no request to me needed: %v", k)
	}
}

// The author's session was reopened by hand after its tab closed: comments go there, no copy starts.
func TestReviewFindingsGoToManuallyOpenedSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &deadExec{})
	_, dev := h.inReview("PROJ-17")
	h.fx.manual = map[string][]string{dev.Worktree: {"t9"}}
	before, _ := h.started()
	h.prs("PROJ-17", autoReview("abc1234", 1))
	if n, _ := h.started(); n != before || len(h.sent("t9")) != 1 {
		t.Fatalf("comments go to the hand-opened session t9, no new tab: runs %d→%d, sent %v", before, n, h.fx.sent)
	}
}

// Out of rounds the subtask goes back to Dev without starting; my answer becomes the Dev agent's task in its
// session, and the count starts over after my decision.
func TestReviewRoundsLimit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-17", SubSpec{Skip: []string{"Research"}})
	dev := s.start()
	for round := 1; round <= 3; round++ {
		dev.report("success", "fixed")
		rep := dev.report("changes", "still wrong")
		if round <= 2 && rep.To != "Dev" {
			t.Fatalf("round %d: back to Dev, not %q", round, rep.To)
		}
	}
	v := h.show("PROJ-17")
	if len(v.Requests) != 1 || v.Requests[0].Kind != model.ReqRounds || s.view().Stage != "Dev" || s.view().Phase != "ready" {
		t.Fatalf("after the round limit: back to Dev, not started, a request to me: %s %s %+v", s.view().Stage, s.view().Phase, v.Requests)
	}
	starts, _ := h.started()
	must(h.a.Resolve(h.ctx, v.Requests[0].ID, "skip the naming comments, fix the race"))(t)
	if n, _ := h.started(); n != starts || !strings.Contains(h.last(dev.Terminal), "fix the race") || s.view().Phase != "running" {
		t.Fatalf("my answer goes to the live Dev session: starts %d→%d, phase %s, sent %q", starts, n, s.view().Phase, h.last(dev.Terminal))
	}
	dev.report("success", "race fixed")
	if rep := dev.report("changes", "one more"); rep.To != "Dev" {
		t.Fatalf("after my decision the rounds start over: %+v", rep)
	}
}

// After the round limit I told the agent in its tab what to do; it reports from its worktree without a run,
// and tq takes the report as its open session's.
func TestReportFromOpenSessionWithoutRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-19", SubSpec{Skip: []string{"Research"}})
	dev := s.start()
	for range 3 {
		dev.report("success", "fixed")
		dev.report("changes", "still wrong")
	}
	if rep := dev.report("success", "fixed as told in the tab"); rep.To != "Self-review" {
		t.Fatalf("the report of the open Dev session moves the subtask on: %+v", rep)
	}
	if reqs := h.requests("PROJ-19"); len(reqs) != 0 {
		t.Fatalf("the agent went on, the round request is closed: %v", reqs)
	}
}

// I answered the round limit in the agent's tab: once the agent works again after its last run, the watcher takes
// the session as Dev's run, so the board shows it working and the round request closes. Work that began before
// that run ended is the agent finishing its own report, not my task.
func TestWatcherPicksUpSessionAfterRoundLimit(t *testing.T) {
	t.Parallel()
	fx := &stateExec{state: agents.State{Live: true, State: "working"}}
	h := newHarness(t, fx)
	s := h.inDev("PROJ-20", SubSpec{Skip: []string{"Research"}})
	dev := s.start()
	for range 3 {
		dev.report("success", "fixed")
		dev.report("changes", "still wrong")
	}
	fx.state = agents.State{Live: true, State: "working", Since: time.Now().Add(-time.Hour)}
	h.watch()
	if v := s.view(); v.Phase != "ready" || len(h.requests("PROJ-20")) != 1 {
		t.Fatalf("working since before the last run ended is not my task: %s %v", v.Phase, h.requests("PROJ-20"))
	}
	fx.state = agents.State{Live: true, State: "working", Since: time.Now().Add(time.Hour)}
	h.watch()
	if v := s.view(); v.Phase != "running" || v.Run == nil || v.Run.Terminal != dev.Terminal || len(h.requests("PROJ-20")) != 0 {
		t.Fatalf("the Dev session is taken as the stage's run: %s %+v %v", v.Phase, v.Run, h.requests("PROJ-20"))
	}
	if rep := dev.report("success", "fixed as told"); rep.To != "Self-review" {
		t.Fatalf("its report moves the subtask on: %+v", rep)
	}
}

// The Dev agent already runs again (started by hand) when I answer the round request: the answer goes to it, no error.
func TestRoundAnswerToRunningAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-22", SubSpec{Skip: []string{"Research"}})
	dev := s.start()
	for range 3 {
		dev.report("success", "fixed")
		dev.report("changes", "still wrong")
	}
	id := h.show("PROJ-22").Requests[0].ID
	s.start()
	must(h.a.Resolve(h.ctx, id, "fix only the race"))(t)
	if msg := h.last(dev.Terminal); !strings.Contains(msg, "fix only the race") {
		t.Fatalf("the running agent gets my decision: %q", msg)
	}
}

// A round request from before tq returned the subtask to Dev has no run: answering it starts nothing, as the
// subtask still sits at the reviewer's stage.
func TestOldRoundRequestStartsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-21", SubSpec{Skip: []string{"Research"}})
	s.move("Self-review")
	must0(h.a.store.Write(h.ctx, func(tx *store.Tx) error {
		task := must(tx.TaskByRef("PROJ-21"))(t)
		sub := must(tx.SubBySuffix(task.ID, "a"))(t)
		_, err := tx.OpenRequestOnce(task.ID, &sub.ID, model.ReqRounds, "3 rounds", "run:1")
		return err
	}))(t)
	before, _ := h.started()
	must(h.a.Resolve(h.ctx, h.show("PROJ-21").Requests[0].ID, "fix the race"))(t)
	if n, _ := h.started(); n != before {
		t.Fatalf("an old request does not start the reviewer: %d→%d", before, n)
	}
}

func TestMoveCancelsActiveRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-18", SubSpec{Skip: []string{"Research"}})
	s.start()
	s.move("Todo")
	s.move("Dev")
	if _, err := h.a.StartAgent(h.ctx, "PROJ-18", "a"); err != nil {
		t.Fatalf("after a move the old run is cancelled and a new agent starts: %v", err)
	}
}

func TestReviewFindingsWithoutWakeGoToMe(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	quick := h.a.cfg.Routes["quick"]
	for i := range quick {
		quick[i].Wake = ""
	}
	_, dev := h.inReview("PROJ-19")
	sent := len(h.sent(dev.Terminal))
	h.prs("PROJ-19", autoReview("abc1234", 1))
	if k := h.requests("PROJ-19"); len(h.sent(dev.Terminal)) != sent || !slices.Equal(k, []string{"auto_review"}) {
		t.Fatalf("without wake the agent is not woken, comments come to me: %v %v", h.fx.sent, k)
	}
}

func TestWakeFindsSessionStartedInResearch(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-20", SubSpec{Repo: h.repo()})
	s.move("Research")
	research := s.start()
	if dev := research.report("success", "figured it out"); dev.To != "Dev" || dev.Terminal != research.Terminal {
		t.Fatalf("Dev continues the Research session: %+v", dev)
	}
	research.linkPR("https://bitbucket.example.com/projects/P/repos/r/pull-requests/5")
	s.move("Review", "test: straight to review")
	sent := len(h.sent(research.Terminal))
	h.prs("PROJ-20", autoReview("abc1234", 1))
	if n, _ := h.started(); len(h.sent(research.Terminal)) != sent+1 || n != 1 {
		t.Fatalf("comments must reach the session started in Research: %v, runs %d", h.fx.sent, n)
	}
}

func TestReviewerTabNamedByStage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	dev := h.inDev("PROJ-21", SubSpec{Title: "API", Skip: []string{"Research"}}).start()
	dev.report("success", "code ready")
	if d, r := h.fx.started[0], h.fx.started[1]; d.Name != "PROJ-21-a · API" || d.Tab != "Dev" || r.Tab != "Self-review" || r.Space != "space-1" {
		t.Fatalf("one workspace per subtask, tabs per stage: %+v / %+v", d, r)
	}
	dev.report("pass", "clean")
	if !slices.Equal(h.fx.closed, []string{"t2"}) {
		t.Fatalf("the reviewer tab closes after its report, the Dev session does not: %v", h.fx.closed)
	}
	for _, e := range must(h.a.Log(h.ctx, "PROJ-21", 10))(t) {
		if e.Type == "agent.started" && e.Actor == "me" && strings.Contains(e.Payload, "Self-review") {
			t.Fatal("the reviewer was started by the agent's report, not by me")
		}
	}
}

func TestReportClosesWaitingRequest(t *testing.T) {
	t.Parallel()
	fx := &stateExec{}
	h := newHarness(t, fx)
	dev := h.inDev("PROJ-22", SubSpec{Skip: []string{"Research"}}).start()
	fx.state = agents.State{Live: true, State: "idle", Since: time.Now().Add(-10 * time.Minute)}
	h.watch()
	if k := h.requests("PROJ-22"); len(k) != 1 {
		t.Fatalf("the agent is quiet, so an agent_blocked request: %v", k)
	}
	dev.report("fail", "did not work")
	if slices.Contains(h.requests("PROJ-22"), "agent_blocked") {
		t.Fatal("the agent reported, agent_blocked is cleared")
	}
}

func TestShorten(t *testing.T) {
	t.Parallel()
	got := shorten("Add to the strutil package a function Reverse(s string) string: reverses a string", 40)
	if got != "Add to the strutil package a function…" {
		t.Fatalf("%q", got)
	}
	if shorten("API", 40) != "API" {
		t.Fatal("short text is left as is")
	}
}

// With a subtask note the brief points to the ticket instead of retelling it.
func TestNoteReachesAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.a.Runtime.TicketIssue = func(context.Context, string) (string, string, error) {
		return "Do X", "Ticket description", nil
	}
	s := h.inDev("PROJ-40", SubSpec{Skip: []string{"Research"}, Note: "A wrapper over runc; ADR: https://x/adr"})
	s.start()
	task := h.fx.started[0].Task
	if strings.Contains(task, "Ticket description") {
		t.Fatalf("the ticket description was retold:\n%s", task)
	}
	h.golden("note-task.md", task)
	note := "  New decision  "
	if v := s.update(SubPatch{Note: &note}); v.Subtasks[0].Note != "New decision" {
		t.Fatalf("note: %q", v.Subtasks[0].Note)
	}
}

// The rework tab was closed and work went on in the old one: the next rework goes to the old one too.
func TestClosedTabNotResumed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.fx.dead = map[string]bool{}
	s := h.inDev("PROJ-9", SubSpec{Route: "image"})
	dev := s.start()
	report := func(outcome model.Outcome, wantTerm string) {
		t.Helper()
		if rep := dev.report(outcome, string(outcome)); rep.Terminal != wantTerm {
			t.Fatalf("%s: tab %q, want %q", outcome, rep.Terminal, wantTerm)
		}
	}
	report("success", "t2")
	h.fx.dead["t1"] = true
	report("changes", "t3")
	// The agent in t1 exited but the tab stayed, claude --resume ran there again; t3 was abandoned.
	h.fx.dead["t1"], h.fx.dead["t3"] = false, true
	h.watch()
	s.move("Self-review", "finished in the old tab")
	s.start()
	report("changes", "t1")
}

func TestStopAgents(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-10", SubSpec{Route: "image"})
	wt := s.start().Worktree
	h.fx.manual = map[string][]string{wt: {"t1", "t7"}} // t7 was opened by hand
	if tabs := s.card().AgentTabs; len(tabs) != 2 {
		t.Fatalf("the board sees live agent tabs in the worktree: %v", tabs)
	}
	if res := s.stop(); res.Tabs != 2 || len(res.Worktrees) != 0 || !slices.Equal(h.fx.closed, []string{"t1", "t7"}) {
		t.Fatalf("close agent tabs, hand-opened ones too; an active subtask keeps its worktree: %+v %v", res, h.fx.closed)
	}
	v := s.view()
	if v.Phase != "ready" || v.Space != "" {
		t.Fatalf("after closing the agent a new one can start: %+v", v)
	}
	if v.Run == nil || v.Run.Status != "cancelled" {
		t.Fatalf("the run is cancelled by me, not lost: %+v", v.Run)
	}
}

// Review restarted the Dev session for comments (tab t2); moving back to Dev continues t2, not the old t1.
func TestDevContinuesSessionWokenByReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s, dev := h.inReview("PROJ-11")
	must0(h.fx.Close(h.ctx, dev.Terminal))(t) // the Dev tab was closed during review
	h.prs("PROJ-11", autoReview("abc1234", 2))
	if n, _ := h.started(); n != 2 {
		t.Fatalf("review comments wake the Dev session in a new tab: runs %d", n)
	}
	s.move("Dev", "one more PR needed")
	if got := s.start(); got.Terminal != "t2" {
		t.Fatalf("Dev continues the live session in t2 instead of opening a new one: %s", got.Terminal)
	}
	if n, _ := h.started(); n != 2 {
		t.Fatalf("no new tabs: %d", n)
	}
}

// An open stage session: the board shows it, --attach takes it without a brief, --new starts a fresh one.
func TestAttachOrFreshSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-12", SubSpec{Route: "image"})
	s.start()
	s.move("Review", "PR opened")
	s.move("Dev", "another PR")
	if tab := s.card().SessionTab; tab != "t1" {
		t.Fatalf("the board must see the open Dev session: %q", tab)
	}
	if got := s.attach(); got.Terminal != "t1" || len(h.fx.started) != 1 {
		t.Fatalf("--attach: the same tab: %+v", got.RunStarted)
	}
	h.golden("attach.md", h.last("t1"))
	s.move("Review", "PR opened")
	s.move("Dev", "another PR")
	if got := s.fresh(); got.Terminal != "t2" || slices.Contains(h.fx.started[1].Argv, "--resume") {
		t.Fatalf("--new: a fresh session in a new tab: %+v %v", got.RunStarted, h.fx.started[1].Argv)
	}
}

// The subtask is closed but the agent tab remains: the board highlights it and the task.
func TestLeftOpenAgentHighlighted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-13", SubSpec{Route: "image"})
	h.fx.manual = map[string][]string{s.start().Worktree: {"t1"}}
	if h.card("PROJ-13").AgentsLeftOpen {
		t.Fatal("an active subtask has its agent open for a reason")
	}
	s.move("Done", "done")
	if v := h.card("PROJ-13"); !v.AgentsLeftOpen || !v.Subtasks[0].LeftOpen || v.Subtasks[0].State.Tone != "stale" {
		t.Fatalf("a closed subtask with a live agent is highlighted: %+v", v.Subtasks[0])
	}
}

// For a closed subtask "Close agent" also removes the worktree, but not with unsaved work.
func TestStopAgentsRemovesWorktreeOfClosedSub(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-14", SubSpec{Route: "image"})
	wt := s.start().Worktree
	s.move("Done", "done")

	draft := filepath.Join(wt, "draft.txt")
	must0(os.WriteFile(draft, []byte("x"), 0o644))(t)
	if _, err := h.a.StopAgents(h.ctx, "PROJ-14", "a"); err == nil || !strings.Contains(err.Error(), "uncommitted files") || len(h.fx.closed) != 0 {
		t.Fatalf("unsaved work: the agent stays open and the error says why: %v %v", err, h.fx.closed)
	}
	must0(os.Remove(draft))(t)
	res := s.stop()
	var left string
	must0(h.a.store.Read(h.ctx, func(tx *store.Tx) error {
		_, s, err := h.a.taskSub(tx, "PROJ-14", "a")
		left = s.Worktree
		return err
	}))(t)
	if !slices.Equal(res.Worktrees, []string{wt}) || dirExists(wt) || left != "" {
		t.Fatalf("a clean worktree of a closed subtask is removed: %+v", res)
	}
}

// A second subtask repository: a worktree on the same branch, shown on the board, removed with the main one.
func TestSecondRepoWorktree(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-12", SubSpec{Route: "image"})
	wt := s.start().Worktree
	chart := gitRepoNamed(t, "chart")

	p := must(h.a.AddWorktree(h.ctx, "", "", filepath.Join(wt, "internal"), chart))(t)
	if p != filepath.Join(h.a.cfg.WorktreesDir, "chart", "PROJ-12-a") {
		t.Fatalf("the second repository's worktree sits next to the others, on the subtask branch: %s", p)
	}
	if again := must(h.a.AddWorktree(h.ctx, "PROJ-12", "a", "", chart))(t); again != p {
		t.Fatalf("a repeat gives the same worktree: %s", again)
	}
	if branch, _ := exec.Command("git", "-C", p, "branch", "--show-current").Output(); strings.TrimSpace(string(branch)) != "PROJ-12-a" {
		t.Fatalf("branch: %s", branch)
	}
	if _, err := h.a.AddWorktree(h.ctx, "PROJ-12", "a", "", gitRepoNamed(t, "backend")); err == nil {
		t.Fatal("another repository with the same directory name must not get someone else's worktree")
	}
	(&agentH{h, RunStarted{Worktree: p}}).ask("tq finds the subtask from the second repository too")
	h.fx.manual = map[string][]string{p: {"t9"}}
	if v := s.card(); !slices.Equal(v.Worktrees, []string{wt, p}) || !slices.Contains(v.AgentTabs, "t9") {
		t.Fatalf("board: worktrees %v, tabs %v", v.Worktrees, v.AgentTabs)
	}

	must(h.a.CancelSub(h.ctx, "PROJ-12", "a", "not needed"))(t)
	draft := filepath.Join(p, "draft.yaml")
	must0(os.WriteFile(draft, []byte("x"), 0o644))(t)
	if _, err := h.a.StopAgents(h.ctx, "PROJ-12", "a"); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("unsaved work in the second worktree blocks removal: %v", err)
	}
	must0(os.Remove(draft))(t)
	if res := s.stop(); len(res.Worktrees) != 2 || dirExists(p) || dirExists(wt) {
		t.Fatalf("a closed subtask has both worktrees removed: %+v", res)
	}
	if w := s.view().Worktrees; len(w) != 0 {
		t.Fatalf("after removal the subtask has no worktrees: %v", w)
	}
}

func TestWatchDuringAgentStart(t *testing.T) {
	t.Parallel()
	fx := &slowExec{}
	h := newHarness(t, fx)
	s := h.inDev("PROJ-11", SubSpec{Route: "image"})

	fx.during = func() {
		h.a.WatchAgents(h.ctx)
		if k := h.requests("PROJ-11"); len(k) != 0 {
			t.Fatalf("the tab is still opening, that is not an agent exit: %v", k)
		}
	}
	s.start()
	if k, v := h.requests("PROJ-11"), s.view(); len(k) != 0 || v.Phase != "running" {
		t.Fatalf("a watcher pass mid-start is not an agent exit: requests %v, phase %s", k, v.Phase)
	}
	s.stop()
	s.move("Self-review")

	// A start slower than agentStartGrace: the watcher drops the run, and the opened tab brings it back.
	fx.during = func() {
		now := h.a.store.Now
		h.a.store.Now = func() time.Time { return now().Add(agentStartGrace + time.Minute) }
		h.a.WatchAgents(h.ctx)
		h.a.store.Now = now
		if k := h.requests("PROJ-11"); len(k) != 1 {
			t.Fatalf("a run without a tab past agentStartGrace gets a stalled request: %v", k)
		}
	}
	rev := s.start()
	if k, v := h.requests("PROJ-11"), s.view(); len(k) != 0 || v.Phase != "running" {
		t.Fatalf("the tab opened, the run goes on again: requests %v, phase %s", k, v.Phase)
	}
	must(h.a.Report(h.ctx, rev.Run, "", "pass", "done", ""))(t)
}

// A background agent (background = true): no tab or worktree, questions via tq ask, report by run number.
func TestBackgroundObserver(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	route := slices.Clone(h.a.cfg.Routes["feature-service"])
	route[route.Index("Observation")].Background = true
	h.a.cfg.Routes["feature-service"] = route
	s := h.sub("PROJ-50", SubSpec{Route: "feature-service", Repo: h.repo()})
	s.update(SubPatch{Check: &CheckSpec{Text: new("no errors")}})
	s.move("Merged")
	h.release("PROJ-50", ReleaseFact{Sub: "a", Started: true, Deployed: true, Version: "v1"})
	h.watch()
	n, spec := h.started()
	if n != 1 || !spec.Background {
		t.Fatalf("after the rollout the background observer starts by itself: %d %+v", n, spec)
	}
	h.golden("background-observer.md", spec.Task)
	v := s.view()
	if len(v.Worktrees) != 0 || v.Run == nil {
		t.Fatalf("a background agent needs no worktree, the run goes on: %+v", v)
	}
	(&agentH{h, RunStarted{Run: v.Run.ID}}).report("pass", "metrics are normal")
	if st := s.view().Stage; st != "Done" {
		t.Fatalf("an observer's pass closes the subtask: %s", st)
	}
}

// hc could not open a tab: the run is recorded as failed and the subtask can be started again.
func TestStartFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.fx.startErr = errors.New("hc: no connection to Herdr")
	s := h.inDev("PROJ-51", SubSpec{Route: "quick"})
	if _, err := h.a.StartAgent(h.ctx, "PROJ-51", "a"); err == nil || !strings.Contains(err.Error(), "no connection") {
		t.Fatalf("the hc error reaches the caller: %v", err)
	}
	if n := h.events("PROJ-51", "agent.start_failed"); n != 1 {
		t.Fatalf("event agent.start_failed: %d", n)
	}
	h.fx.startErr = nil
	if got := s.start(); got.Terminal == "" {
		t.Fatal("after a failure no run hangs, the agent can start again")
	}
}

// The report moved the subtask to the next agent's stage, but that agent failed to start: the report is
// accepted and a "needs me" request carries the start command.
func TestAutostartFailureOpensRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	dev := h.inDev("PROJ-52", SubSpec{Route: "image"}).start()
	h.fx.startErr = errors.New("hc: no connection to Herdr")
	if rep := dev.report("success", "code ready"); rep.To != "Self-review" {
		t.Fatalf("the report is accepted, the subtask is in Self-review: %+v", rep)
	}
	v := h.show("PROJ-52")
	if len(v.Requests) != 1 || v.Requests[0].Kind != model.ReqStalled || !strings.Contains(v.Requests[0].Text, "tq run PROJ-52/a") || !v.Labels.NeedsMe {
		t.Fatalf("a could-not-start request with the command: %+v", v.Requests)
	}
}

// PR CI failed: the Dev agent gets the build link and a CI digest, the request to me is closed.
// The same commit does not wake twice; a new failing commit wakes again.
func TestCIFailureWakesAuthor(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, dev := h.inReview("PROJ-60")
	var digests []string
	h.a.Runtime.CIDigest = func(_ context.Context, url string) (string, error) {
		digests = append(digests, url)
		return "Exit code 1 (Step: test)\n--- FAIL: TestX", nil
	}
	h.prs("PROJ-60", failedCI("abc1234"))
	h.golden("wake-ci.md", h.last(dev.Terminal))
	if k := h.requests("PROJ-60"); len(k) != 0 || h.events("PROJ-60", "agent.woken") != 1 {
		t.Fatalf("the agent woke up, the request to me is closed: %v", k)
	}

	sent := len(h.sent(dev.Terminal))
	h.prs("PROJ-60", failedCI("abc1234"))
	if len(h.sent(dev.Terminal)) != sent || len(digests) != 1 {
		t.Fatalf("same commit: no second wake and no CI digest call: messages %d→%d, digests %d", sent, len(h.sent(dev.Terminal)), len(digests))
	}
	h.prs("PROJ-60", failedCI("def5678"))
	if len(h.sent(dev.Terminal)) != sent+1 {
		t.Fatalf("a new commit failed again, wake again: %d", len(h.sent(dev.Terminal)))
	}
}

// No digest (CI unavailable): the agent still gets the build links.
func TestCIFailureWithoutDigest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, dev := h.inReview("PROJ-61")
	h.a.Runtime.CIDigest = func(context.Context, string) (string, error) { return "", errors.New("no CI token") }
	h.prs("PROJ-61", failedCI("abc1234"))
	h.golden("wake-ci-without-digest.md", h.last(dev.Terminal))
}

// The author's tab was closed: its session restarts with the failed build, the request to me is closed.
func TestCIFailureResumesClosedAuthor(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, dev := h.inReview("PROJ-62")
	must0(h.fx.Close(h.ctx, dev.Terminal))(t)
	h.prs("PROJ-62", failedCI("abc1234"))
	if n, last := h.started(); n != 2 || !strings.Contains(last.Task, "https://ci.example.com/b/9") {
		t.Fatalf("the author restarts with the failed build: %d runs, %q", n, last.Task)
	}
	if k := h.requests("PROJ-62"); len(k) != 0 {
		t.Fatalf("the agent is started, the request is closed: %v", k)
	}
}

// Without wake the agent is not woken: the request to me carries the failed build links.
func TestCIFailureWithoutWakeGoesToMe(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	route := slices.Clone(h.a.cfg.Routes["quick"])
	route[route.Index("Review")].Wake = ""
	h.a.cfg.Routes["quick"] = route
	_, dev := h.inReview("PROJ-63")
	sent := len(h.sent(dev.Terminal))
	h.prs("PROJ-63", failedCI("abc1234"))
	v := h.show("PROJ-63")
	if len(h.sent(dev.Terminal)) != sent || len(v.Requests) != 1 || v.Requests[0].Kind != model.ReqCIFailed || !strings.Contains(v.Requests[0].Text, "https://ci.example.com/b/9") {
		t.Fatalf("the agent is untouched, the request to me has the link: %d→%d %+v", sent, len(h.sent(dev.Terminal)), v.Requests)
	}
}

// Wake skills from the task profile reach the agent, both for failed CI and for review comments.
func TestWakeSkillsFromProfile(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, dev := h.inReview("PROJ-64")
	profile := h.show("PROJ-64").Profile
	p := h.a.cfg.Profiles[profile]
	p.Skills = map[string]string{"on_ci": "team-ci", "on_comments": "team-pr"}
	h.a.cfg.Profiles[profile] = p

	h.prs("PROJ-64", failedCI("abc1234"))
	if last := h.last(dev.Terminal); !strings.Contains(last, "team-ci") || strings.Contains(last, "references/ci.md") {
		t.Fatalf("CI uses the profile skill:\n%s", last)
	}
	h.prs("PROJ-64", autoReview("def5678", 1))
	if last := h.last(dev.Terminal); !strings.Contains(last, "team-pr") {
		t.Fatalf("comments use the profile skill:\n%s", last)
	}
}

// wake alone is enough: failed CI wakes with tq/ci, comments with tq/pr.
func TestWakeWithDefaultSkills(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	route := slices.Clone(h.a.cfg.Routes["quick"])
	i := route.Index("Review")
	route[i].OnComments, route[i].OnCI = "", ""
	h.a.cfg.Routes["quick"] = route
	_, dev := h.inReview("PROJ-65")
	h.prs("PROJ-65", failedCI("abc1234"))
	if last := h.last(dev.Terminal); !strings.Contains(last, "references/ci.md") {
		t.Fatalf("failed CI wakes with tq/ci:\n%s", last)
	}
	h.prs("PROJ-65", autoReview("def5678", 2))
	if last := h.last(dev.Terminal); !strings.Contains(last, "references/pr.md") {
		t.Fatalf("comments wake with tq/pr:\n%s", last)
	}
}

// A conflict and requested changes wake the author like comments do; the same head does not wake twice.
func TestPRProblemsWakeAuthor(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, dev := h.inReview("PROJ-68")
	f := autoReview("abc1234", 0)
	f.AutoReviewDone, f.Conflict = false, true
	h.prs("PROJ-68", f)
	if last := h.last(dev.Terminal); !strings.Contains(last, "conflicts") || !strings.Contains(last, "references/pr.md") {
		t.Fatalf("a conflict wakes the author with tq/pr:\n%s", last)
	}
	if k := h.requests("PROJ-68"); len(k) != 0 {
		t.Fatalf("the agent is woken, the request to me is closed: %v", k)
	}
	sent := len(h.sent(dev.Terminal))
	h.prs("PROJ-68", f)
	f.Conflict, f.Review = false, "changes"
	h.prs("PROJ-68", f)
	if n := len(h.sent(dev.Terminal)); n != sent+1 || !strings.Contains(h.last(dev.Terminal), "asked for changes") {
		t.Fatalf("same conflict wakes once, requested changes wake again: %d→%d\n%s", sent, n, h.last(dev.Terminal))
	}
}

// A failed release at a stage with wake wakes the author with the failure, the link and its CI digest.
func TestReleaseFailureWakesAuthor(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	route := slices.Clone(h.a.cfg.Routes["direct"])
	route[route.Index("Release")].Wake = "Dev"
	h.a.cfg.Routes["direct"] = route
	s := h.inDev("PROJ-69", SubSpec{Route: "direct"})
	dev := s.start()
	s.move("Release")
	h.a.Runtime.CIDigest = func(_ context.Context, url string) (string, error) { return "Step: deploy\nOOMKilled", nil }
	h.release("PROJ-69", ReleaseFact{Sub: "a", Failed: true, Version: "v7", Failure: "rolled back", URL: "https://ci.example.com/b/12"})
	last := h.last(dev.Terminal)
	for _, want := range []string{"rolled back", "https://ci.example.com/b/12", "OOMKilled", "references/ci.md"} {
		if !strings.Contains(last, want) {
			t.Fatalf("the author gets %q:\n%s", want, last)
		}
	}
	if k := h.requests("PROJ-69"); len(k) != 0 {
		t.Fatalf("the agent is woken, the request to me is closed: %v", k)
	}
}

// Failed CI and review comments arrive in one pass with the author's tab closed: the author restarts once
// with both reasons, and both requests to me are closed.
func TestCIAndReviewWakeClosedAuthorOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, dev := h.inReview("PROJ-66")
	must0(h.fx.Close(h.ctx, dev.Terminal))(t)
	f := failedCI("abc1234")
	f.AutoReviewDone, f.AutoReviewCommit, f.AutoReviewFindings = true, "abc1234", 1
	h.prs("PROJ-66", f)
	if n, _ := h.started(); n != 2 {
		t.Fatalf("the author restarts once: runs %d", n)
	}
	_, last := h.started()
	h.golden("wake-ci-and-review.md", last.Task)
	if k := h.requests("PROJ-66"); len(k) != 0 {
		t.Fatalf("the agent is started, the requests are closed: %v", k)
	}
}

// Cancelling a subtask while its agent waits for an answer drops the run and closes its requests;
// a late report does not move it.
func TestCancelStopsRunAndRequests(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.inDev("PROJ-67", SubSpec{Route: "quick"})
	dev := s.start()
	dev.ask("What timeout should I set?")
	must(h.a.CancelSub(h.ctx, "PROJ-67", "a", "not needed"))(t)
	if v := h.show("PROJ-67"); len(v.Requests) != 0 || v.Labels.NeedsMe {
		t.Fatalf("requests of a cancelled subtask are closed: %+v", v.Requests)
	}
	if v := s.view(); v.Run == nil || v.Run.Status != model.RunCancelled || v.Phase != model.PhaseIdle {
		t.Fatalf("the run is dropped, the agent is not awaited: %s %+v", v.Phase, v.Run)
	}
	if _, err := h.a.Report(h.ctx, 0, dev.Worktree, "success", "done", ""); err == nil {
		t.Fatal("a report on a dropped run is an error")
	}
}

// Skill addons are ordinary skills named in the config: the brief lists them, profile ones after shared ones.
func TestSkillAddons(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.a.cfg.SkillAddons = map[string][]string{"tq/dev": {"company-dev"}, "tq/test": {"other"}}
	work, personal := h.a.cfg.Profiles["work"], h.a.cfg.Profiles["personal"]
	work.SkillAddons = map[string][]string{"tq/dev": {"my-dev", "company-dev"}}
	personal.SkillAddons = map[string][]string{"tq/dev": {"personal-dev"}}
	h.a.cfg.Profiles["work"], h.a.cfg.Profiles["personal"] = work, personal
	brief := string(must(os.ReadFile(h.inDev("PROJ-75", SubSpec{Suffix: "a"}).start().Brief))(t))
	want := "work by the skill `tq` (section `references/dev.md`) and its addons `company-dev`, `my-dev` (load them too; where they differ from it, the addons win)"
	if !strings.Contains(brief, want) || strings.Contains(brief, "personal-dev") || strings.Contains(brief, "`other`") {
		t.Fatalf("brief without addons or with foreign ones:\n%s", brief)
	}
}

// One run waits for me again after I answered: each wait calls me, a wait I closed myself does not come back.
func TestAgentWaitsAgainInSameRun(t *testing.T) {
	t.Parallel()
	fx := &stateExec{}
	h := newHarness(t, fx)
	h.inDev("PROJ-23", SubSpec{Skip: []string{"Research"}}).start()
	first := time.Now().Add(-10 * time.Minute)
	fx.state = agents.State{Live: true, State: "idle", Since: first}
	h.watch()
	fx.state = agents.State{Live: true, State: "working", Since: first.Add(time.Minute)}
	h.watch()
	if k := h.requests("PROJ-23"); len(k) != 0 {
		t.Fatalf("the agent works again: %v", k)
	}
	fx.state = agents.State{Live: true, State: "idle", Since: first.Add(5 * time.Minute)}
	h.watch()
	v := h.show("PROJ-23")
	if len(v.Requests) != 1 || v.Requests[0].Kind != "agent_blocked" {
		t.Fatalf("the second wait calls me too: %+v", v.Requests)
	}
	must(h.a.Resolve(h.ctx, v.Requests[0].ID, "later"))(t)
	h.watch()
	if k := h.requests("PROJ-23"); len(k) != 0 {
		t.Fatalf("the wait I closed came back: %v", k)
	}
}

// The watcher may miss the short work between a confirmed dialog and the next wait: the dialog request goes
// stale and the wait for an answer replaces it.
func TestDialogRequestGoesWhenAgentWaitsForAnswer(t *testing.T) {
	t.Parallel()
	fx := &stateExec{}
	h := newHarness(t, fx)
	h.inDev("PROJ-24", SubSpec{Skip: []string{"Research"}}).start()
	at := time.Now().Add(-10 * time.Minute)
	fx.state = agents.State{Live: true, State: "blocked", Kind: "permission", Msg: "run go test", Since: at}
	h.watch()
	fx.state = agents.State{Live: true, State: "idle", Since: at.Add(time.Minute)}
	h.watch()
	v := h.show("PROJ-24")
	if len(v.Requests) != 1 || !strings.Contains(v.Requests[0].Text, "waiting for your answer") {
		t.Fatalf("one request, about the answer: %+v", v.Requests)
	}
	fx.state = agents.State{Live: false}
	h.watch()
	if k := h.requests("PROJ-24"); !slices.Equal(k, []string{"stalled"}) {
		t.Fatalf("an exited agent waits for nothing: %v", k)
	}
}

// workdir = "task": no repository needed, the agent works in the task folder and reports with --run.
func TestTaskDirStage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-80", SubSpec{Route: "notes"})
	s.move("Draft")
	run := s.start()
	dir := must(h.a.TaskDir(h.ctx, "PROJ-80"))(t)
	if _, spec := h.started(); spec.Folder != dir || run.Worktree != "" {
		t.Fatalf("the agent runs in the task folder %s: %+v, worktree %q", dir, spec, run.Worktree)
	}
	if v := s.view(); len(v.Worktrees) != 0 {
		t.Fatalf("the task folder is not a worktree: tq would remove it on close: %v", v.Worktrees)
	}
	brief := string(must(os.ReadFile(run.Brief))(t))
	if !strings.Contains(brief, fmt.Sprintf("--run %d", run.Run)) || strings.Contains(brief, "branch `") {
		t.Fatalf("brief: report with --run, no branch:\n%s", brief)
	}
	// Another subtask's agent in the same task folder is not this one's to close.
	h.fx.manual = map[string][]string{dir: {run.Terminal, "t9"}}
	if tabs := s.card().AgentTabs; !slices.Equal(tabs, []string{run.Terminal}) {
		t.Fatalf("the board offers to close the agent it started: %v", tabs)
	}
	// Back for rework with the session still open: the board offers it, --attach takes it.
	s.move("Accept", "draft ready")
	s.move("Draft", "redo the summary")
	if tab := s.card().SessionTab; tab != run.Terminal {
		t.Fatalf("the board must see the open Draft session: %q", tab)
	}
	if got := s.attach(); got.Terminal != run.Terminal {
		t.Fatalf("--attach: the same tab: %+v", got.RunStarted)
	}
}

// A subtask on a code route left without a repository from before: I get a request, and it closes once
// the repository is set.
func TestRemindRepo(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-81", SubSpec{})
	must0(h.a.store.Write(h.ctx, func(tx *store.Tx) error {
		task := must(tx.TaskByRef("PROJ-81"))(t)
		return tx.SetSubRepo(must(tx.SubBySuffix(task.ID, "a"))(t).ID, "")
	}))(t)
	for range 2 {
		must0(h.a.RemindRepo(h.ctx))(t)
	}
	if reqs := h.show("PROJ-81").Requests; len(reqs) != 1 || reqs[0].Kind != model.ReqNoRepo || !strings.Contains(reqs[0].Text, "--repo") {
		t.Fatalf("one request with the hint: %+v", reqs)
	}
	must(h.a.UpdateSub(h.ctx, "PROJ-81", "a", SubPatch{Repo: new(h.repo())}))(t)
	if reqs := h.requests("PROJ-81"); len(reqs) != 0 {
		t.Fatalf("the repository is set, the request is closed: %+v", reqs)
	}
}

// A slow Herdr app: the run was bound to a terminal that failed, while its session works in another tab.
// The watcher moves the run to that tab, so the agent's report counts and its one-off tab closes after it.
func TestWatcherRebindsRunToItsSession(t *testing.T) {
	h := newHarness(t)
	h.fx.dead = map[string]bool{}
	s := h.inDev("PROJ-1", SubSpec{Route: "image"})
	s.start().report(model.Success, "code ready")
	n, review := h.started()
	if s.view().Stage != "Self-review" || review.Session == "" {
		t.Fatalf("stage %s, session %q", s.view().Stage, review.Session)
	}
	lost := "t" + strconv.Itoa(n)
	h.fx.started = append(h.fx.started, review)
	live := "t" + strconv.Itoa(n+1)
	h.fx.spaceOf[live] = h.fx.spaceOf[lost]
	h.fx.dead[lost] = true

	h.watch()
	if v := s.view(); v.Run == nil || v.Run.Terminal != live || v.Run.Status != model.RunRunning {
		t.Fatalf("run %+v, want it on %s", v.Run, live)
	}
	(&agentH{h, RunStarted{Worktree: s.view().Worktrees[0]}}).report(model.Pass, "clean")
	if !slices.Contains(h.fx.closed, live) {
		t.Fatalf("closed %v, want the live tab %s", h.fx.closed, live)
	}
}
