package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/store"
)

func newApp(t testing.TB) *App {
	t.Helper()
	dir := t.TempDir()
	// Own config, not the shipped example: editing the example must not break tests, nor tests pin it.
	cfg, err := config.Load(filepath.Join("testdata", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "tq.db"), filepath.Join(dir, "changed"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg.TasksDir = filepath.Join(dir, "tasks")
	cfg.WorktreesDir = filepath.Join(dir, "worktrees")
	a := New(cfg, st, "me")
	// Claude trust marks go to a temporary .claude.json, not the real one.
	claude := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(claude, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.trustFolder = func(folder string) error { return agents.TrustIn(claude, folder) }
	a.claudeTrusts = func(folder string) bool { return agents.TrustedIn(claude, folder) }
	return a
}

// must(call)(t) stops only the current test: a panic would bring down the package and hide other results.
func must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatalf("%v", err)
		}
		return v
	}
}

func sub(t testing.TB, a *App, key, suffix string) SubView {
	t.Helper()
	v := must(a.Show(context.Background(), key))(t)
	for _, s := range v.Subtasks {
		if s.Suffix == suffix {
			return s
		}
	}
	t.Fatalf("no subtask %s", suffix)
	return SubView{}
}

func TestApplyPRs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.sub("PROJ-1", SubSpec{Suffix: "a"})
	b := h.sub("PROJ-1", SubSpec{Suffix: "b", After: []string{"a:Observation"}})
	a.move("Review", "the watcher will find the PR")
	b.move("Dev", "demo")

	open := PRFact{Sub: "a", Repo: "svc-a", Number: 41, State: "open", CI: "failed", Source: "branch"}
	h.prs("PROJ-1", open)
	if v := h.show("PROJ-1"); len(v.Requests) != 1 || v.Requests[0].Kind != "ci_failed" || v.Requests[0].Sub != "a" {
		t.Fatalf("want a ci_failed request for a: %+v", v.Requests)
	}
	h.prs("PROJ-1", open)
	if k := h.requests("PROJ-1"); len(k) != 1 {
		t.Fatalf("a repeat must not multiply requests: %v", k)
	}
	open.CI = "ok"
	h.prs("PROJ-1", open)
	if k := h.requests("PROJ-1"); len(k) != 0 {
		t.Fatalf("CI turned green, the request must close: %v", k)
	}

	merged := open
	merged.State = "merged"
	h.prs("PROJ-1", merged)
	if st := a.view().Stage; st != "Merged" {
		t.Fatalf("after the merge a must wait for release: %s", st)
	}
	if n, _ := h.started(); n != 0 {
		t.Fatalf("a merge into a watcher stage starts no agent: %d", n)
	}

	// b merged while a is not yet in observation: a dependency violation.
	h.prs("PROJ-1", merged, PRFact{Sub: "b", Repo: "svc-b", Number: 17, State: "merged", Source: "branch"})
	if st := b.view().Stage; st != "Merged" {
		t.Fatalf("b leaves Dev after the merge: %s", st)
	}
	if k := h.requests("PROJ-1"); !slices.Equal(k, []string{"dep_violated"}) {
		t.Fatalf("want dep_violated: %v", k)
	}
	var watcherMoves int
	for _, e := range must(h.a.Log(h.ctx, "PROJ-1", 50))(t) {
		if e.Actor == "watcher" && e.Type == "sub.moved" {
			watcherMoves++
		}
	}
	if watcherMoves != 2 {
		t.Errorf("watcher moves in history: %d", watcherMoves)
	}
}

func TestApplyPRsLeavesOpenAndUnassigned(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-2", SubSpec{})
	s.move("Review", "the watcher will find the PR")
	h.prs("PROJ-2",
		PRFact{Sub: "a", Repo: "svc", Number: 1, State: "merged"},
		PRFact{Sub: "a", Repo: "svc", Number: 2, State: "open"},
		PRFact{Repo: "other", Number: 9, State: "open"})
	if st := s.view().Stage; st != "Review" {
		t.Fatalf("while a PR is open, the subtask stays in Review: %s", st)
	}
	if loose := h.show("PROJ-2").LoosePRs; len(loose) != 1 || loose[0].Number != 9 {
		t.Fatalf("unassigned PR: %+v", loose)
	}
}

// A subtask with a merged PR returned to Dev for the next PR is not moved back by the watcher.
func TestMovedBackAfterMergeStays(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-3", SubSpec{Route: "quick"})
	s.move("Review", "the watcher will find the PR")
	merged := PRFact{Sub: "a", Repo: "svc", Number: 1, State: "merged"}
	h.prs("PROJ-3", merged)
	if st := s.view().Stage; st != "Done" {
		t.Fatalf("PR merged, past Review: %s", st)
	}
	s.move("Dev", "one more PR needed")
	h.prs("PROJ-3", merged)
	if st := s.view().Stage; st != "Dev" {
		t.Fatalf("a long-merged PR does not move a returned subtask: %s", st)
	}
}

func TestAutoReviewRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-3", SubSpec{}).move("Review", "the watcher will find the PR")
	pr := PRFact{Sub: "a", Repo: "PROJ/svc", Number: 5, State: "open", Head: "abc1234def000", CI: "ok",
		AutoReviewDone: true, AutoReviewCommit: "0000000", AutoReviewFindings: 2}
	h.prs("PROJ-3", pr)
	if k := h.requests("PROJ-3"); len(k) != 0 {
		t.Fatalf("a review of an old commit must not call me: %v", k)
	}
	pr.AutoReviewCommit = "abc1234"
	h.prs("PROJ-3", pr)
	v := h.show("PROJ-3")
	if len(v.Requests) != 1 || v.Requests[0].Kind != "auto_review" {
		t.Fatalf("want auto_review: %+v", v.Requests)
	}
	must(h.a.Resolve(h.ctx, v.Requests[0].ID, "do not fix"))(t)
	h.prs("PROJ-3", pr)
	if k := h.requests("PROJ-3"); len(k) != 0 {
		t.Fatalf("a closed request for the same commit came back: %v", k)
	}
}

func TestApplyRelease(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-4", SubSpec{})
	s.update(SubPatch{Check: &CheckSpec{Template: "manual"}})
	s.move("Merged")
	h.release("PROJ-4", ReleaseFact{Sub: "a", Started: true, Version: "v10"})
	if v := s.view(); v.Stage != "Observation" || v.Phase != "waiting" {
		t.Fatalf("after the release start: %s/%s", v.Stage, v.Phase)
	}
	h.release("PROJ-4", ReleaseFact{Sub: "a", Started: true, Deployed: true, Version: "v10", DeployedAt: time.Now()})
	v := h.show("PROJ-4")
	if len(v.Requests) != 1 || v.Requests[0].Kind != "check_me" {
		t.Fatalf("I check myself, so want a request: %+v", v.Requests)
	}
	must(h.a.Resolve(h.ctx, v.Requests[0].ID, "all fine"))(t)
	if v := s.view(); v.Stage != "Done" || v.Status != "done" {
		t.Fatalf("after my check: %s/%s", v.Stage, v.Status)
	}
}

func TestImageRoute(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-30", SubSpec{Suffix: "dind", Route: "image"})
	s.move("Review", "test")
	h.prs("PROJ-30", PRFact{Sub: "dind", Repo: "DO/base-images", Number: 1, URL: "u", State: "merged", Head: "h", CI: "ok"})
	if st := s.view().Stage; st != "Published" {
		t.Fatalf("after the merge, waiting for the image: %s", st)
	}
	h.images("PROJ-30", ImageFact{Sub: "dind", Images: []string{"team/dind:1.0.0"}, Missing: []string{"team/dind:1.0.0"}})
	if st := s.view().Stage; st != "Published" {
		t.Fatal("no image yet, so the subtask stays")
	}
	must0(h.a.RemindRelease(h.ctx, time.Nanosecond))(t)
	if reqs := h.show("PROJ-30").Requests; len(reqs) != 1 || !strings.Contains(reqs[0].Text, "image") {
		t.Fatalf("image reminder: %+v", reqs)
	}
	h.images("PROJ-30", ImageFact{Sub: "dind", Images: []string{"team/dind:1.0.0"}})
	if st := s.view().Stage; st != "Done" {
		t.Fatalf("image published, so Done: %s", st)
	}
}

func TestImageMissingInPR(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-31", SubSpec{Route: "image"}).move("Published", "test")
	h.images("PROJ-31", ImageFact{Sub: "a"})
	if k := h.requests("PROJ-31"); !slices.Equal(k, []string{"no_image"}) {
		t.Fatalf("no image in the PR, so I am called: %v", k)
	}
}

func must0(err error) func(testing.TB) {
	return func(t testing.TB) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v", err)
		}
	}
}

func TestSetOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-41", ""))(t)
	for _, s := range []string{"a", "b", "c", "d"} {
		must(a.AddSub(ctx, "PROJ-41", SubSpec{Suffix: s, Title: s, Repo: gitRepo(t)}))(t)
	}
	must(a.UpdateSub(ctx, "PROJ-41", "c", SubPatch{Order: new(1)}))(t)
	v := must(a.UpdateSub(ctx, "PROJ-41", "a", SubPatch{Order: new(4)}))(t)
	var got []string
	for _, s := range v.Subtasks {
		got = append(got, fmt.Sprintf("%d%s", s.Order, s.Suffix))
	}
	if strings.Join(got, " ") != "1c 2b 3d 4a" {
		t.Fatalf("order: %v", got)
	}
	if _, err := a.UpdateSub(ctx, "PROJ-41", "a", SubPatch{Order: new(9)}); err == nil {
		t.Fatal("a place outside the list is an error")
	}
}

// sub update is atomic: an error in one field leaves the others unchanged.
func TestUpdateSubAtomic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-42", ""))(t)
	must(a.AddSub(ctx, "PROJ-42", SubSpec{Suffix: "a", Title: "Old", Repo: gitRepo(t)}))(t)
	if _, err := a.UpdateSub(ctx, "PROJ-42", "a", SubPatch{Title: new("New"), After: []string{"nope"}}); err == nil {
		t.Fatal("a dependency on a missing subtask must be rejected")
	}
	if s := sub(t, a, "PROJ-42", "a"); s.Title != "Old" {
		t.Fatalf("the title changed despite the error: %s", s.Title)
	}
}

// --drop-after removes a dependency before --after, so one command replaces the list.
func TestDropDep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-43", ""))(t)
	for _, s := range []string{"a", "b", "c"} {
		must(a.AddSub(ctx, "PROJ-43", SubSpec{Suffix: s, Title: s, Repo: gitRepo(t)}))(t)
	}
	must(a.UpdateSub(ctx, "PROJ-43", "c", SubPatch{After: []string{"a"}}))(t)
	v := must(a.UpdateSub(ctx, "PROJ-43", "c", SubPatch{DropAfter: []string{"a"}, After: []string{"b"}}))(t)
	if d := subView(&v, "c").Deps; len(d) != 1 || d[0].On != "b" {
		t.Fatalf("dependencies of c: %+v", d)
	}
	if _, err := a.UpdateSub(ctx, "PROJ-43", "c", SubPatch{DropAfter: []string{"a"}}); err == nil {
		t.Fatal("removing a missing dependency is an error")
	}
}

// A conflict and a request for changes call me once per head; an approval with a green build means ready.
func TestPRConflictAndPeopleReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-40", SubSpec{}).move("Review", "the watcher will find the PR")
	pr := PRFact{Sub: "a", Repo: "PROJ/svc", Number: 5, URL: "u", State: "open", Head: "h1", CI: "ok", Conflict: true, Review: "approved"}
	h.prs("PROJ-40", pr)
	if k := h.requests("PROJ-40"); !slices.Equal(k, []string{"conflict"}) {
		t.Fatalf("a conflict blocks ready: %v", k)
	}
	pr.Conflict, pr.Head = false, "h2"
	h.prs("PROJ-40", pr)
	if k := h.requests("PROJ-40"); !slices.Equal(k, []string{"merge_ready"}) {
		t.Fatalf("approved, green, no conflict: %v", k)
	}
	pr.Review, pr.Head = "changes", "h3"
	h.prs("PROJ-40", pr)
	v := h.show("PROJ-40")
	if len(v.Requests) != 1 || v.Requests[0].Kind != "changes_requested" || v.Requests[0].Tone != "answer" || v.Tone != "answer" {
		t.Fatalf("changes requested: %+v tone %q", v.Requests, v.Tone)
	}
	must(h.a.Resolve(h.ctx, v.Requests[0].ID, "seen"))(t)
	h.prs("PROJ-40", pr)
	if k := h.requests("PROJ-40"); len(k) != 0 {
		t.Fatalf("a closed request for the same head came back: %v", k)
	}
}

func TestReleaseFailed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-41", SubSpec{})
	s.move("Merged")
	h.release("PROJ-41", ReleaseFact{Sub: "a", Failed: true, Version: "v7", Failure: "rolled back"})
	v := h.show("PROJ-41")
	if len(v.Requests) != 1 || v.Requests[0].Kind != "release_failed" || v.Tone != "broken" || s.view().Stage != "Merged" {
		t.Fatalf("a failed release calls me and does not move: %+v %s", v.Requests, s.view().Stage)
	}
	h.release("PROJ-41", ReleaseFact{Sub: "a", Started: true, Version: "v8"})
	if k := h.requests("PROJ-41"); slices.Contains(k, "release_failed") || s.view().Stage == "Merged" {
		t.Fatalf("the next release starts: %v %s", k, s.view().Stage)
	}
}

// Notices keep their key; a missing one closes only with the full list, a new tone is a new request.
func TestNotices(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-42", SubSpec{})
	alert := NoticeFact{Sub: "a", Key: "alert-1", Tone: "broken", Text: "5xx up"}
	check := NoticeFact{Key: "check", Tone: "ok", Text: "smoke passed"}
	h.notices("PROJ-42", true, alert, check)
	h.notices("PROJ-42", true, alert, check)
	v := h.show("PROJ-42")
	if k := h.requests("PROJ-42"); !slices.Equal(k, []string{"notice_broken", "notice_ok"}) || v.Tone != "broken" || sub(t, h.a, "PROJ-42", "a").Tone != "broken" {
		t.Fatalf("two notices once each: %v %q", k, v.Tone)
	}
	h.notices("PROJ-42", false, check)
	if k := h.requests("PROJ-42"); len(k) != 2 {
		t.Fatalf("a partial list closes nothing: %v", k)
	}
	alert.Tone = "answer"
	h.notices("PROJ-42", true, alert)
	if k := h.requests("PROJ-42"); !slices.Equal(k, []string{"notice_answer"}) {
		t.Fatalf("new tone replaces the old one, the dropped notice closes: %v", k)
	}
}

// The hosting's can_merge decides: non-blocking findings do not stop it, a missing approval does.
func TestCanMergeDecides(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-43", SubSpec{}).move("Review", "the watcher will find the PR")
	pr := PRFact{Sub: "a", Repo: "PROJ/svc", Number: 5, URL: "u", State: "open", Head: "h1", CI: "ok",
		AutoReviewDone: true, AutoReviewCommit: "h1", Review: "approved", CanMerge: new(false)}
	h.prs("PROJ-43", pr)
	if k := h.requests("PROJ-43"); len(k) != 0 {
		t.Fatalf("approved and clean, but the hosting would not merge: %v", k)
	}
	pr.CanMerge, pr.AutoReviewFindings, pr.Review = new(true), 1, ""
	h.prs("PROJ-43", pr)
	if k := h.requests("PROJ-43"); !slices.Contains(k, "merge_ready") || !slices.Contains(k, "auto_review") {
		t.Fatalf("the hosting would merge despite a finding: %v", k)
	}
}
