package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// pipelineHarness: trusted clones and a board limit, so only the case under test holds agents back.
func pipelineHarness(t *testing.T, maxAgents int) *harness {
	h := newHarness(t)
	h.a.cfg.Pipeline.MaxAgents = maxAgents
	h.w.cfg.Pipeline.MaxAgents = maxAgents
	return h
}

func (h *harness) trustedSub(key string, spec SubSpec) *subH {
	h.Helper()
	s := h.sub(key, spec)
	repo := s.view().Repo
	must0(h.a.store.Write(h.ctx, func(tx *store.Tx) error { return tx.TrustRepo(repo) }))(h)
	return s
}

func (h *harness) pipeline(key string, opts PipelineOptions) TaskView {
	h.Helper()
	v, _, err := h.a.StartPipeline(h.ctx, key, opts)
	return must(v, err)(h)
}

// agentOf is the running agent of the subtask, as if it called tq from its worktree.
func (s *subH) agentOf() *agentH {
	s.h.Helper()
	v := s.view()
	if len(v.Worktrees) == 0 {
		s.h.Fatalf("%s has no worktree", s.suffix)
	}
	return &agentH{s.h, RunStarted{Worktree: v.Worktrees[0]}}
}

func stages(h *harness, key string) string {
	var out []string
	for _, s := range h.show(key).Subtasks {
		out = append(out, s.Suffix+":"+s.Stage)
	}
	return strings.Join(out, " ")
}

func TestPipelineKeepsBoardLimit(t *testing.T) {
	h := pipelineHarness(t, 2)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick"})
	h.trustedSub("PROJ-1", SubSpec{Suffix: "c", Route: "quick"})

	v := h.pipeline("PROJ-1", PipelineOptions{})
	if got := stages(h, "PROJ-1"); got != "a:Dev b:Dev c:Todo" {
		t.Fatalf("after start: %s", got)
	}
	if v.Pipeline == nil || v.Pipeline.Running != 2 || v.Status != model.TaskInProgress {
		t.Fatalf("pipeline view %+v, status %s", v.Pipeline, v.Status)
	}
	// A failed stage waits for me but frees its place.
	a.agentOf().report(model.Fail, "cannot build")
	if got := stages(h, "PROJ-1"); got != "a:Dev b:Dev c:Dev" {
		t.Fatalf("after a failed: %s", got)
	}
	if n, _ := h.started(); n != 3 {
		t.Fatalf("started %d agents, want 3", n)
	}
}

func TestPipelineStartsWhatDependenciesAllow(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick", After: []string{"a:Open PR"}})

	h.pipeline("PROJ-1", PipelineOptions{})
	if got := stages(h, "PROJ-1"); got != "a:Dev b:Todo" {
		t.Fatalf("after start: %s", got)
	}
	a.agentOf().report(model.Success, "code ready")
	if got := stages(h, "PROJ-1"); got != "a:Open PR b:Dev" {
		t.Fatalf("after a reached Open PR: %s", got)
	}
	if v := h.show("PROJ-1"); v.Pipeline.Running != 2 {
		t.Fatalf("running %d, want 2: a's Open PR and b's Dev", v.Pipeline.Running)
	}
	if h.events("PROJ-1", "sub.moved") == 0 {
		t.Fatal("no move events")
	}
}

// The task's own limit holds back new subtasks, while a subtask already on its way goes on.
func TestPipelineTaskLimitPrefersStartedSubtasks(t *testing.T) {
	h := pipelineHarness(t, 5)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick"})

	h.pipeline("PROJ-1", PipelineOptions{Max: 1})
	if got := stages(h, "PROJ-1"); got != "a:Dev b:Todo" {
		t.Fatalf("after start: %s", got)
	}
	a.agentOf().report(model.Success, "code ready")
	if got := stages(h, "PROJ-1"); got != "a:Open PR b:Todo" {
		t.Fatalf("after a's Dev: %s", got)
	}
	if v := h.show("PROJ-1"); v.Pipeline == nil || v.Pipeline.Running != 1 {
		t.Fatalf("running %+v, want 1", v.Pipeline)
	}
}

// An autostart over the limit waits at its stage; the pipeline starts it once a place frees up.
func TestPipelineDefersAutostartOverLimit(t *testing.T) {
	h := pipelineHarness(t, 5)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	b := h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick"})
	h.pipeline("PROJ-1", PipelineOptions{})

	h.a.cfg.Pipeline.MaxAgents, h.w.cfg.Pipeline.MaxAgents = 1, 1
	a.agentOf().report(model.Success, "code ready")
	if v := h.show("PROJ-1"); a.view().Stage != "Open PR" || v.Pipeline.Running != 1 {
		t.Fatalf("a at %s, running %d: the Open PR agent must wait", a.view().Stage, v.Pipeline.Running)
	}
	sent := len(h.sent("t1"))
	b.agentOf().report(model.Fail, "stuck")
	if v := h.show("PROJ-1"); v.Pipeline.Running != 1 || len(h.sent("t1")) != sent+1 {
		t.Fatalf("running %d: a's Open PR must start in its session once b freed its place", v.Pipeline.Running)
	}
}

func TestPipelineFinishedTellsSession(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.fx.spaceOf = map[string]string{"s1": "task-space"}
	id := h.taskID("PROJ-1")
	must0(h.a.store.Write(h.ctx, func(tx *store.Tx) error { return tx.SetTaskSession(id, "s1", "task-space") }))(h)

	h.pipeline("PROJ-1", PipelineOptions{Until: "open pr"})
	a.agentOf().report(model.Success, "code ready")
	if v := h.show("PROJ-1"); v.Pipeline != nil {
		t.Fatalf("pipeline still on: %+v", v.Pipeline)
	}
	msg := h.last("s1")
	if !strings.Contains(msg, "every subtask got to Open PR") || !strings.Contains(msg, "`a` A — Open PR: code ready") {
		t.Fatalf("session message:\n%s", msg)
	}
	if slices.Contains(h.requests("PROJ-1"), string(model.ReqPipelineDone)) {
		t.Fatal("a request although the session was told")
	}
	if h.events("PROJ-1", "pipeline.finished") != 1 {
		t.Fatal("no pipeline.finished event")
	}
}

func TestPipelineFinishedWithoutSessionAsksMe(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.pipeline("PROJ-1", PipelineOptions{Until: "Open PR"})
	a.agentOf().report(model.Success, "code ready")
	if !slices.Contains(h.requests("PROJ-1"), string(model.ReqPipelineDone)) {
		t.Fatalf("requests %v, want %s", h.requests("PROJ-1"), model.ReqPipelineDone)
	}
}

func TestPipelineStop(t *testing.T) {
	h := pipelineHarness(t, 1)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick"})
	h.pipeline("PROJ-1", PipelineOptions{})
	if v := must(h.a.StopPipeline(h.ctx, "PROJ-1"))(t); v.Pipeline != nil {
		t.Fatal("pipeline still on")
	}
	a.agentOf().report(model.Fail, "stuck")
	if got := stages(h, "PROJ-1"); got != "a:Dev b:Todo" {
		t.Fatalf("a stopped pipeline started b: %s", got)
	}
}

func TestPipelineCheck(t *testing.T) {
	h := pipelineHarness(t, 3)
	h.sub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "notes"})

	c := must(h.a.CheckPipeline(h.ctx, "PROJ-1", PipelineOptions{Until: "Nowhere"}))(t)
	want := []string{"a: Claude does not trust", "no subtask route has stage Nowhere"}
	if len(c.Errors) != len(want) {
		t.Fatalf("errors %q, want %q", c.Errors, want)
	}
	for i, w := range want {
		if !strings.HasPrefix(c.Errors[i], w) {
			t.Fatalf("error %q, want %q…", c.Errors[i], w)
		}
	}
	if len(c.Warnings) != 1 || !strings.HasPrefix(c.Warnings[0], "b: stage Ready for me waits for me") {
		t.Fatalf("warnings %q", c.Warnings)
	}
	if _, _, err := h.a.StartPipeline(h.ctx, "PROJ-1", PipelineOptions{}); err == nil || h.show("PROJ-1").Pipeline != nil {
		t.Fatalf("started despite errors: %v", err)
	}
}

// A subtask that cannot start asks me; the other pipelines go on.
func TestPipelineSubtaskThatCannotStart(t *testing.T) {
	h := pipelineHarness(t, 5)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	b := h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick", After: []string{"a:Open PR"}})
	h.trustedSub("PROJ-2", SubSpec{Suffix: "c", Route: "quick"})
	h.pipeline("PROJ-1", PipelineOptions{})

	task := h.taskID("PROJ-1")
	must0(h.a.store.Write(h.ctx, func(tx *store.Tx) error {
		s, err := tx.SubBySuffix(task, "b")
		if err != nil {
			return err
		}
		return tx.SetSubRepo(s.ID, "")
	}))(h)
	a.agentOf().report(model.Success, "code ready")
	if b.view().Stage != "Dev" || !slices.Contains(h.requests("PROJ-1"), string(model.ReqStalled)) {
		t.Fatalf("b at %s, requests %v: want Dev and a stalled request", b.view().Stage, h.requests("PROJ-1"))
	}
	h.pipeline("PROJ-2", PipelineOptions{})
	if got := stages(h, "PROJ-2"); got != "c:Dev" {
		t.Fatalf("PROJ-2: %s", got)
	}
}

// With close the pipeline tidies up a Done subtask, also after it finished at an earlier stage.
func TestPipelineClosesDone(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.pipeline("PROJ-1", PipelineOptions{Until: "Open PR", Close: true})
	tree := a.view().Worktrees[0]
	a.agentOf().report(model.Success, "code ready")
	if v := h.show("PROJ-1"); v.Pipeline != nil {
		t.Fatalf("pipeline still on: %+v", v.Pipeline)
	}
	if len(h.fx.closed) != 0 {
		t.Fatalf("closed %v before Done", h.fx.closed)
	}
	a.move("Done", "merged by hand")
	if !slices.Contains(h.fx.closed, "t1") || dirExists(tree) || len(a.view().Worktrees) != 0 {
		t.Fatalf("closed %v, worktree %s left: %v", h.fx.closed, tree, a.view().Worktrees)
	}
	if h.a.AdvancePipelines(h.ctx); h.a.anyPipeline(h.ctx) {
		t.Fatal("the finished pipeline stays with nothing left to close")
	}
}

// A worktree folder deleted by hand counts as removed, so the pipeline does not close the subtask on every pass.
func TestPipelineClosesDoneWithDeletedWorktree(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.pipeline("PROJ-1", PipelineOptions{Close: true})
	must0(os.RemoveAll(a.view().Worktrees[0]))(h)
	a.move("Done", "merged by hand")
	if len(a.view().Worktrees) != 0 {
		t.Fatalf("the deleted worktree stays recorded: %v", a.view().Worktrees)
	}
	closed := len(h.fx.closed)
	for range 3 {
		must0(errors.Join(h.a.AdvancePipelines(h.ctx)...))(h)
	}
	if len(h.fx.closed) != closed || h.a.anyPipeline(h.ctx) {
		t.Fatalf("closed again: %v, pipeline left: %v", h.fx.closed, h.a.anyPipeline(h.ctx))
	}
}

func TestTrustWithoutRepo(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.sub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	if c := must(h.a.CheckPipeline(h.ctx, "PROJ-1", PipelineOptions{}))(t); len(c.Errors) != 1 {
		t.Fatalf("errors %q, want the trust one", c.Errors)
	}
	a.update(SubPatch{Trust: true})
	if c := must(h.a.CheckPipeline(h.ctx, "PROJ-1", PipelineOptions{}))(t); len(c.Errors) != 0 {
		t.Fatalf("errors %q after --trust", c.Errors)
	}
}

func TestPipelineKeepsDoneWithUnsavedWork(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.pipeline("PROJ-1", PipelineOptions{Close: true})
	tree := a.view().Worktrees[0]
	must0(os.WriteFile(filepath.Join(tree, "draft.txt"), []byte("x"), 0o644))(h)
	a.move("Done", "merged by hand")
	h.watch()
	must0(errors.Join(h.a.AdvancePipelines(h.ctx)...))(h)
	if len(h.fx.closed) != 0 || !dirExists(tree) {
		t.Fatalf("closed %v despite unsaved work", h.fx.closed)
	}
	if got := h.requests("PROJ-1"); len(slices.DeleteFunc(got, func(k string) bool { return k != string(model.ReqNotClosed) })) != 1 {
		t.Fatalf("requests %v, want one %s", h.requests("PROJ-1"), model.ReqNotClosed)
	}
}

// The final subtask waits for the others up to the pipeline's stage, gets their results in its brief and
// takes the summing up from the task session.
func TestPipelineFinalSubtask(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	b := h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick"})
	fin := h.sub("PROJ-1", SubSpec{Suffix: "sum", Route: "summary", Final: true})
	h.fx.spaceOf = map[string]string{"s1": "task-space"}
	id := h.taskID("PROJ-1")
	must0(h.a.store.Write(h.ctx, func(tx *store.Tx) error { return tx.SetTaskSession(id, "s1", "task-space") }))(h)

	h.pipeline("PROJ-1", PipelineOptions{Until: "Open PR"})
	if d := fin.view().Deps; len(d) != 2 || !d[0].Auto || d[0].Until != "Open PR" || d[1].On != "b" {
		t.Fatalf("final deps %+v", d)
	}
	a.agentOf().report(model.Success, "api ready")
	if got := stages(h, "PROJ-1"); got != "a:Open PR b:Dev sum:Todo" {
		t.Fatalf("after a: %s", got)
	}
	b.agentOf().report(model.Success, "db ready")
	if got := stages(h, "PROJ-1"); got != "a:Open PR b:Open PR sum:Summary" {
		t.Fatalf("after b: %s", got)
	}
	_, spec := h.started()
	if !strings.Contains(spec.Task, "`a` A — Open PR: api ready") || !strings.Contains(spec.Task, "`b` B — Open PR: db ready") {
		t.Fatalf("final brief without results:\n%s", spec.Task)
	}
	if len(h.sent("s1")) != 0 {
		t.Fatalf("the session was told although the final subtask sums up: %v", h.sent("s1"))
	}
}

func TestFinalSubtaskRules(t *testing.T) {
	h := pipelineHarness(t, 3)
	h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	b := h.trustedSub("PROJ-1", SubSpec{Suffix: "b", Route: "quick", After: []string{"a"}})
	h.sub("PROJ-1", SubSpec{Suffix: "sum", Route: "summary", Final: true})

	if _, err := h.a.AddSub(h.ctx, "PROJ-1", SubSpec{Suffix: "sum2", Title: "S", Route: "summary", Final: true}); err == nil {
		t.Fatal("a second final subtask")
	}
	if _, err := h.a.UpdateSub(h.ctx, "PROJ-1", "b", SubPatch{After: []string{"sum"}}); err == nil {
		t.Fatal("a dependency on the final subtask")
	}
	yes := true
	if _, err := h.a.UpdateSub(h.ctx, "PROJ-1", "a", SubPatch{Final: &yes}); err == nil {
		t.Fatal("a final subtask another one waits for")
	}
	// Without a pipeline the final subtask waits for the end of the others' routes.
	if d := h.show("PROJ-1").Subtasks[2].Deps; len(d) != 2 || d[0].Until != "Done" {
		t.Fatalf("final deps %+v", d)
	}
	if b.view().Final {
		t.Fatal("b became final")
	}
}

func TestFinalSubtaskInTaskDoc(t *testing.T) {
	h := pipelineHarness(t, 3)
	h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	h.sub("PROJ-1", SubSpec{Suffix: "sum", Route: "summary"})
	doc := must(h.a.ExportTask(h.ctx, "PROJ-1"))(t)
	doc = strings.Replace(doc, "[[sub]]\nsuffix = \"sum\"", "[[sub]]\nfinal = true\nsuffix = \"sum\"", 1)
	parsed := must(ParseTaskDoc(doc))(t)
	must(h.a.EditTask(h.ctx, "PROJ-1", parsed))(t)
	if !h.show("PROJ-1").Subtasks[1].Final {
		t.Fatal("final not applied")
	}
	if !strings.Contains(must(h.a.ExportTask(h.ctx, "PROJ-1"))(t), "final = true") {
		t.Fatal("final not exported")
	}
}

// The board's "pipeline" button: the task session checks the task by the skill; an open one is told so.
func TestTaskSessionForPipeline(t *testing.T) {
	h := pipelineHarness(t, 3)
	must(h.a.NewTask(h.ctx, "X", "PROJ-1", ""))(t)
	first := must(h.a.StartPlanner(h.ctx, "PROJ-1", true))(t)
	if !strings.Contains(h.fx.started[0].Task, "references/pipeline.md") || strings.Contains(h.fx.started[0].Task, "create subtasks with") {
		t.Fatalf("first message:\n%s", h.fx.started[0].Task)
	}
	must(h.a.StartPlanner(h.ctx, "PROJ-1", false))(t)
	if len(h.sent(first.Terminal)) != 0 {
		t.Fatal("a plain reopen sent something")
	}
	must(h.a.StartPlanner(h.ctx, "PROJ-1", true))(t)
	if !strings.Contains(h.last(first.Terminal), "references/pipeline.md") {
		t.Fatalf("the open session was not asked: %v", h.sent(first.Terminal))
	}
}

// Nobody sits at a pipeline agent's tab to approve its plan: the brief and the next stage's message say so.
func TestPipelineAgentsDoNotWaitForPlanOK(t *testing.T) {
	h := pipelineHarness(t, 3)
	a := h.trustedSub("PROJ-1", SubSpec{Suffix: "a", Route: "quick"})
	b := h.trustedSub("PROJ-2", SubSpec{Suffix: "b", Route: "quick"})
	const note = "runs in a pipeline"
	h.pipeline("PROJ-1", PipelineOptions{})
	if _, spec := h.started(); !strings.Contains(spec.Task, note) {
		t.Fatalf("Dev brief without the pipeline note:\n%s", spec.Task)
	}
	a.agentOf().report(model.Success, "code ready")
	if !strings.Contains(h.last("t1"), note) {
		t.Fatalf("Open PR message without the pipeline note:\n%s", h.last("t1"))
	}
	b.move("Dev")
	b.start()
	if _, spec := h.started(); strings.Contains(spec.Task, note) {
		t.Fatalf("a brief outside a pipeline has the note:\n%s", spec.Task)
	}
}
