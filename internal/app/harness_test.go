package app

import (
	"cmp"
	"context"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// harness writes test scenarios in board terms: subtask, agent, watcher facts. Only it knows App signatures;
// any failing step stops the test.
type harness struct {
	testing.TB
	ctx context.Context
	a   *App
	w   *App // watcher: same store, config and executor, its own event actor
	fx  *fakeExec
}

// newHarness builds an App with a fake hc (fakeExec by default; exec wraps it with other behavior).
func newHarness(t testing.TB, exec ...interface {
	agents.Executor
	base() *fakeExec
}) *harness {
	t.Helper()
	a := newApp(t)
	var ex interface {
		agents.Executor
		base() *fakeExec
	} = &fakeExec{}
	if len(exec) > 0 {
		ex = exec[0]
	}
	a.Runtime = &Runtime{Exec: ex, RunsDir: filepath.Join(t.TempDir(), "runs")}
	w := New(a.cfg, a.store, "watcher")
	w.Runtime, w.trustFolder, w.claudeTrusts = a.Runtime, a.trustFolder, a.claudeTrusts
	return &harness{TB: t, ctx: context.Background(), a: a, w: w, fx: ex.base()}
}

func (f *fakeExec) base() *fakeExec { return f }

func (h *harness) repo() string { return gitRepo(h) }

// sub adds a subtask (suffix "a" by default, a clone on a code route), creating task key if it does not exist yet.
func (h *harness) sub(key string, spec SubSpec) *subH {
	h.Helper()
	must(h.a.NewTask(h.ctx, "X", key, ""))(h)
	if spec.Suffix == "" {
		spec.Suffix = "a"
	}
	if spec.Title == "" {
		spec.Title = strings.ToUpper(spec.Suffix)
	}
	if spec.Repo == "" && h.a.cfg.Routes[cmp.Or(spec.Route, h.a.cfg.DefaultRoute)].NeedsRepo() {
		spec.Repo = h.repo()
	}
	must(h.a.AddSub(h.ctx, key, spec))(h)
	return &subH{h, key, spec.Suffix}
}

// inDev is a subtask with a repository in Dev: almost every agent scenario starts so.
func (h *harness) inDev(key string, spec SubSpec) *subH {
	h.Helper()
	s := h.sub(key, spec)
	s.move("Dev")
	return s
}

func (h *harness) show(key string) TaskView {
	h.Helper()
	return must(h.a.Show(h.ctx, key))(h)
}

// card is the task on the board: live agent tabs show only here, Show does not query them.
func (h *harness) card(key string) TaskView {
	h.Helper()
	for _, v := range must(h.a.Board(h.ctx, ScopeActive))(h).Tasks {
		if v.Key == key {
			return v
		}
	}
	h.Fatalf("%s is not on the board", key)
	return TaskView{}
}

// requests are the kinds of the task's open requests, in order.
func (h *harness) requests(key string) []string {
	h.Helper()
	var kinds []string
	for _, r := range h.show(key).Requests {
		kinds = append(kinds, string(r.Kind))
	}
	return kinds
}

func (h *harness) events(key, typ string) int {
	h.Helper()
	return events(h, h.a, key, typ)
}

func (h *harness) taskID(key string) int64 {
	h.Helper()
	var id int64
	must0(h.a.store.Read(h.ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(key)
		id = t.ID
		return err
	}))(h)
	return id
}

// prs, release, images run a watcher pass over the task with these facts.
func (h *harness) prs(key string, facts ...PRFact) {
	h.Helper()
	must0(h.w.ApplyPRs(h.ctx, h.taskID(key), facts))(h)
}

func (h *harness) release(key string, f ReleaseFact) {
	h.Helper()
	must0(h.w.ApplyRelease(h.ctx, h.taskID(key), f))(h)
}

func (h *harness) images(key string, facts ...ImageFact) {
	h.Helper()
	must0(h.w.ApplyImages(h.ctx, h.taskID(key), facts))(h)
}

func (h *harness) notices(key string, complete bool, facts ...NoticeFact) {
	h.Helper()
	must0(h.w.ApplyNotices(h.ctx, h.taskID(key), facts, complete))(h)
}

// watch runs the watcher's agent pass.
func (h *harness) watch() {
	h.Helper()
	if errs := h.a.WatchAgents(h.ctx); len(errs) > 0 {
		h.Fatal(errs)
	}
}

// sent lists messages sent to the tab; last is the latest one.
func (h *harness) sent(term string) []string { return h.fx.sent[term] }

func (h *harness) last(term string) string {
	h.Helper()
	msgs := h.fx.sent[term]
	if len(msgs) == 0 {
		h.Fatalf("nothing was sent to tab %s", term)
	}
	return msgs[len(msgs)-1]
}

// started is how many agents were started, and the last of them.
func (h *harness) started() (int, agents.Spec) {
	h.Helper()
	if len(h.fx.started) == 0 {
		return 0, agents.Spec{}
	}
	return len(h.fx.started), h.fx.started[len(h.fx.started)-1]
}

type subH struct {
	h           *harness
	key, suffix string
}

func (s *subH) move(stage string, reason ...string) MoveOutcome {
	s.h.Helper()
	return must(s.h.a.MoveSub(s.h.ctx, s.key, s.suffix, stage, strings.Join(reason, "")))(s.h)
}

func (s *subH) view() SubView {
	s.h.Helper()
	return sub(s.h, s.h.a, s.key, s.suffix)
}

// card is the subtask on the board, with live agent tabs.
func (s *subH) card() SubView {
	s.h.Helper()
	v := s.h.card(s.key)
	return *subView(&v, s.suffix)
}

func (s *subH) update(p SubPatch) TaskView {
	s.h.Helper()
	return must(s.h.a.UpdateSub(s.h.ctx, s.key, s.suffix, p))(s.h)
}

func (s *subH) start() *agentH {
	s.h.Helper()
	return &agentH{s.h, must(s.h.a.StartAgent(s.h.ctx, s.key, s.suffix))(s.h)}
}

func (s *subH) fresh() *agentH {
	s.h.Helper()
	return &agentH{s.h, must(s.h.a.StartFresh(s.h.ctx, s.key, s.suffix))(s.h)}
}

func (s *subH) attach() *agentH {
	s.h.Helper()
	return &agentH{s.h, must(s.h.a.AttachAgent(s.h.ctx, s.key, s.suffix))(s.h)}
}

func (s *subH) stop() Stopped {
	s.h.Helper()
	return must(s.h.a.StopAgents(s.h.ctx, s.key, s.suffix))(s.h)
}

// agentH is an agent as tq sees it: it calls tq from its worktree, a background one by run number.
type agentH struct {
	h *harness
	RunStarted
}

func (g *agentH) where() (int64, string) {
	if g.Worktree != "" {
		return 0, g.Worktree
	}
	return g.Run, ""
}

func (g *agentH) report(outcome model.Outcome, summary string) Reported {
	g.h.Helper()
	run, cwd := g.where()
	return must(g.h.a.Report(g.h.ctx, run, cwd, outcome, summary, ""))(g.h)
}

func (g *agentH) ask(text string) int64 {
	g.h.Helper()
	run, cwd := g.where()
	return must(g.h.a.Ask(g.h.ctx, run, cwd, text))(g.h)
}

func (g *agentH) linkPR(url string) {
	g.h.Helper()
	run, cwd := g.where()
	must(g.h.a.LinkPR(g.h.ctx, run, cwd, url))(g.h)
}

// openPR: the Dev agent delivered code, opened a PR and reported, so a quick-route subtask goes to Review.
func (g *agentH) openPR(number string) {
	g.h.Helper()
	g.report("success", "code ready")
	g.linkPR("https://bitbucket.example.com/projects/PROJ/repos/x/pull-requests/" + number)
	g.report("success", "PR opened")
}

var update = flag.Bool("update", false, "rewrite the golden files in testdata/golden")

var (
	uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	tmpRe  = regexp.MustCompile(`(/private)?` + regexp.QuoteMeta(filepath.Clean(os.TempDir())) + `/[^/\s]+/\d+`)
)

// golden compares text with testdata/golden/<name>, temp dirs and session ids replaced by markers.
// For an intended text change: go test ./internal/app -run <Test> -update, then review the golden diff.
func (h *harness) golden(name, got string) {
	h.Helper()
	got = tmpRe.ReplaceAllString(uuidRe.ReplaceAllString(got, "<uuid>"), "<tmp>")
	path := filepath.Join("testdata", "golden", name)
	if *update {
		must0(os.MkdirAll(filepath.Dir(path), 0o755))(h)
		must0(os.WriteFile(path, []byte(got), 0o644))(h)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		h.Fatalf("%v — create it: go test ./internal/app -run %s -update", err, h.Name())
	}
	if got != string(want) {
		h.Fatalf("text differs from %s (-update rewrites the golden file):\n%s", path, got)
	}
}
