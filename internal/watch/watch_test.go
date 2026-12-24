package watch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/app"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/store"

	"go.asvdev.tech/herdr-tq/internal/facts"
)

type fakePRs map[string][]facts.PRFact

func (f fakePRs) Find(_ context.Context, t facts.WatchTarget) ([]facts.PRFact, error) {
	if facts, ok := f[t.Key]; ok {
		return facts, nil
	}
	return nil, errors.New("bitbucket unavailable")
}

type fakeSignals struct {
	asked []string
	facts []facts.SignalFact
}

func (f *fakeSignals) Find(_ context.Context, t facts.WatchTarget) ([]facts.SignalFact, error) {
	f.asked = append(f.asked, t.Key)
	return f.facts, nil
}

// The signals adapter is asked only about tasks with a subtask waiting for a signal, and its fact moves it on.
func TestSignalsAskedOnlyWhenAwaited(t *testing.T) {
	ctx := context.Background()
	me, w := setup(t)
	for _, key := range []string{"PROJ-1", "PROJ-2"} {
		must(me.NewTask(ctx, "", key, ""))(t)
		must(me.AddSub(ctx, key, app.SubSpec{Suffix: "a", Title: "A", Route: "approval"}))(t)
		must(me.StartTask(ctx, key))(t)
	}
	must(me.MoveSub(ctx, "PROJ-2", "a", "Approval", ""))(t)
	sig := &fakeSignals{facts: []facts.SignalFact{{Sub: "a", Name: "legal_approved", Done: true}}}
	w.Signals = sig
	if _, err := w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sig.asked, []string{"PROJ-2"}) || must(me.Show(ctx, "PROJ-2"))(t).Subtasks[0].Stage != "Done" {
		t.Fatalf("asked about %v; PROJ-2 must move on", sig.asked)
	}
}

func setup(t *testing.T) (*app.App, *Watcher) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	fixture, err := os.ReadFile(filepath.Join("..", "app", "testdata", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "tq.db"), filepath.Join(dir, "changed"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	me := app.New(cfg, st, "me")
	w := &Watcher{App: app.New(cfg, st, "watcher"), DataDir: dir, Now: time.Now}
	return me, w
}

func TestOnceAppliesFactsAndRecordsErrors(t *testing.T) {
	ctx := context.Background()
	me, w := setup(t)
	for _, key := range []string{"PROJ-1", "PROJ-2"} {
		if _, err := me.NewTask(ctx, "", key, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := me.AddSub(ctx, key, app.SubSpec{Suffix: "a", Title: "A", Repo: clone(t)}); err != nil {
			t.Fatal(err)
		}
		if _, err := me.MoveSub(ctx, key, "a", "Review", "the watcher will find the PR"); err != nil {
			t.Fatal(err)
		}
	}
	w.PRs = fakePRs{"PROJ-1": {{Sub: "a", Repo: "svc", Number: 1, State: "merged"}}}
	w.PRsEvery = time.Hour

	st, err := w.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks != 2 || len(st.Errors) != 1 || !strings.HasPrefix(st.Errors[0], "PROJ-2: ") {
		t.Fatalf("one error, for PROJ-2; PROJ-1 handled: %+v", st)
	}
	v, err := me.Show(ctx, "PROJ-1")
	if err != nil {
		t.Fatal(err)
	}
	if v.Subtasks[0].Stage != "Merged" {
		t.Fatalf("PROJ-1/a after merge: %s", v.Subtasks[0].Stage)
	}
	if _, err := os.Stat(filepath.Join(w.DataDir, "watch.json")); err != nil {
		t.Fatalf("status not written: %v", err)
	}
}

// While a pass runs, a second one (launchd or a manual tq watch) gets ErrBusy and does nothing.
func TestOverlappingPassIsBusy(t *testing.T) {
	ctx := context.Background()
	me, w := setup(t)
	must(me.NewTask(ctx, "", "PROJ-1", ""))(t)
	must(me.StartTask(ctx, "PROJ-1"))(t)
	c := &countPRs{}
	w.PRs = c
	blocked := make(chan struct{})
	release := make(chan struct{})
	first := &Watcher{App: w.App, DataDir: w.DataDir, Now: w.Now, PRs: blockingPRs{blocked, release}}
	done := make(chan error)
	go func() { _, err := first.Once(ctx); done <- err }()
	<-blocked
	if _, err := w.Once(ctx); !errors.Is(err, ErrBusy) || c.n != 0 {
		t.Fatalf("second pass: ErrBusy without polling: %v, polls %d", err, c.n)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := w.Once(ctx); err != nil {
		t.Fatalf("the lock is released after the first pass: %v", err)
	}
}

// blockingPRs holds the pass until the test releases it.
type blockingPRs struct{ blocked, release chan struct{} }

func (b blockingPRs) Find(context.Context, facts.WatchTarget) ([]facts.PRFact, error) {
	close(b.blocked)
	<-b.release
	return nil, nil
}

type authFailPRs struct{ calls int }

func (a *authFailPRs) Find(context.Context, facts.WatchTarget) ([]facts.PRFact, error) {
	a.calls++
	return nil, fmt.Errorf("bitbucket: %w", facts.ErrAuth)
}

// The adapter needs a login: the other tasks would fail the same way, so the pass skips them.
func TestAuthErrorStopsPRPolling(t *testing.T) {
	ctx := context.Background()
	me, w := setup(t)
	for _, key := range []string{"PROJ-1", "PROJ-2", "PROJ-3"} {
		must(me.NewTask(ctx, "", key, ""))(t)
		must(me.StartTask(ctx, key))(t)
	}
	src := &authFailPRs{}
	w.PRs = src
	st, err := w.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if src.calls != 1 || len(st.Errors) != 1 || !strings.Contains(st.Errors[0], "needs a login") {
		t.Fatalf("one poll and one auth error: polls %d, %v", src.calls, st.Errors)
	}
}

type fakeReleases struct {
	resets int
	facts  map[string][]facts.ReleaseFact
}

func (f *fakeReleases) Reset() { f.resets++ }
func (f *fakeReleases) Find(_ context.Context, t facts.WatchTarget) ([]facts.ReleaseFact, error) {
	return f.facts[t.Key], nil
}

// A rollout fact moves the subtask from Merged to observation; the release cache resets every pass.
func TestReleaseFactsApplied(t *testing.T) {
	ctx := context.Background()
	me, w := setup(t)
	must(me.NewTask(ctx, "", "PROJ-1", ""))(t)
	must(me.AddSub(ctx, "PROJ-1", app.SubSpec{Suffix: "a", Title: "A", Route: "feature-service", Repo: clone(t)}))(t)
	must(me.MoveSub(ctx, "PROJ-1", "a", "Merged", ""))(t)
	rel := &fakeReleases{facts: map[string][]facts.ReleaseFact{}}
	w.Releases = rel
	if _, err := w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	rel.facts["PROJ-1"] = []facts.ReleaseFact{{Sub: "a", Started: true, Deployed: true, Version: "v2", DeployedAt: time.Now()}}
	if _, err := w.Once(ctx); err != nil {
		t.Fatal(err)
	}
	v := must(me.Show(ctx, "PROJ-1"))(t)
	if rel.resets != 2 || v.Subtasks[0].Stage != "Observation" {
		t.Fatalf("resets %d; subtask after rollout: %s", rel.resets, v.Subtasks[0].Stage)
	}
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

type countPRs struct{ n int }

func (c *countPRs) Find(context.Context, facts.WatchTarget) ([]facts.PRFact, error) {
	c.n++
	return nil, nil
}

func TestPRsCadence(t *testing.T) {
	ctx := context.Background()
	me, w := setup(t)
	if _, err := me.NewTask(ctx, "", "PROJ-1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := me.StartTask(ctx, "PROJ-1"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	w.Now = func() time.Time { return now }
	c := &countPRs{}
	w.PRs, w.PRsEvery = c, 5*time.Minute

	for _, step := range []struct {
		after time.Duration
		force bool
		want  int
	}{
		{0, false, 1},               // first pass polls PRs
		{time.Minute, false, 1},     // a minute later — too early
		{5 * time.Minute, false, 2}, // 5 minutes after the last poll — time
		{time.Minute, true, 3},      // a manual pass always polls
	} {
		now = now.Add(step.after)
		w.Force = step.force
		if _, err := w.Once(ctx); err != nil {
			t.Fatal(err)
		}
		if c.n != step.want {
			t.Fatalf("after %s (force=%v): PR polls %d, expected %d", step.after, step.force, c.n, step.want)
		}
	}
}

// clone is a folder that passes for a local clone: tq checks only that it has .git.
func clone(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}
