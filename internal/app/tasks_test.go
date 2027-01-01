package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/model"
)

func events(t testing.TB, a *App, key, typ string) int {
	t.Helper()
	n := 0
	for _, e := range must(a.Log(context.Background(), key, 100))(t) {
		if e.Type == typ {
			n++
		}
	}
	return n
}

// backlog → in progress → closed → in progress. Not closable means closing needs a reason; a closed task
// cannot be started or paused; a repeated start or reopen changes nothing.
func TestTaskLifecycleRules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-30", ""))(t)
	if v := must(a.Show(ctx, "PROJ-30"))(t); v.Status != model.TaskBacklog {
		t.Fatalf("a new task is in backlog: %s", v.Status)
	}
	must(a.StartTask(ctx, "PROJ-30"))(t)
	must(a.StartTask(ctx, "PROJ-30"))(t)
	if n := events(t, a, "PROJ-30", "task.started"); n != 1 {
		t.Fatalf("a repeated start writes no event: %d", n)
	}

	_, err := a.CloseTask(ctx, "PROJ-30", "")
	var nr *model.NeedsReasonError
	if !errors.As(err, &nr) || nr.Violations[0].Code != "not_closable" {
		t.Fatalf("an empty task does not close without a reason: %v", err)
	}
	if v := must(a.CloseTask(ctx, "PROJ-30", "done off the board"))(t); v.Status != model.TaskDone {
		t.Fatalf("closes with a reason: %s", v.Status)
	}
	if _, err := a.CloseTask(ctx, "PROJ-30", "again"); !errors.Is(err, model.ErrAlreadyDone) {
		t.Fatalf("a closed task does not close twice: %v", err)
	}
	var ue *UsageError
	if _, err := a.StartTask(ctx, "PROJ-30"); !errors.As(err, &ue) {
		t.Fatalf("a closed task cannot be started without reopen: %v", err)
	}
	if _, err := a.PauseTask(ctx, "PROJ-30", a.store.Now().Add(time.Hour), ""); !errors.As(err, &ue) {
		t.Fatalf("a closed task cannot be paused: %v", err)
	}

	if v := must(a.ReopenTask(ctx, "PROJ-30"))(t); v.Status != model.TaskInProgress {
		t.Fatalf("reopen returns to in progress: %s", v.Status)
	}
	must(a.ReopenTask(ctx, "PROJ-30"))(t)
	if n := events(t, a, "PROJ-30", "task.reopened"); n != 1 {
		t.Fatalf("reopening an open task writes no event: %d", n)
	}
}

// A task with everything done closes without a reason.
func TestClosableClosesWithoutReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-31", ""))(t)
	must(a.StartTask(ctx, "PROJ-31"))(t)
	must(a.AddSub(ctx, "PROJ-31", SubSpec{Suffix: "a", Title: "A", Route: "quick", Repo: gitRepo(t)}))(t)
	if v := must(a.Show(ctx, "PROJ-31"))(t); v.Labels.Closable {
		t.Fatal("a subtask in Todo: too early to close")
	}
	must(a.MoveSub(ctx, "PROJ-31", "a", "Done", "done"))(t)
	if v := must(a.Show(ctx, "PROJ-31"))(t); !v.Labels.Closable {
		t.Fatalf("all subtasks done, so closable: %+v", v.Labels)
	}
	must(a.CloseTask(ctx, "PROJ-31", ""))(t)
}

// Pause: the end is in the future; a paused task is not stale; unpausing is immediate.
func TestPause(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a.store.Now = func() time.Time { return now }
	must(a.NewTask(ctx, "X", "PROJ-32", ""))(t)
	must(a.StartTask(ctx, "PROJ-32"))(t)
	var ue *UsageError
	if _, err := a.PauseTask(ctx, "PROJ-32", now.Add(-time.Hour), ""); !errors.As(err, &ue) {
		t.Fatalf("a pause into the past is an error: %v", err)
	}
	must(a.PauseTask(ctx, "PROJ-32", now.Add(30*24*time.Hour), "waiting for review"))(t)
	now = now.Add(10 * 24 * time.Hour) // past stale_after
	v := must(a.Show(ctx, "PROJ-32"))(t)
	if !v.Labels.Paused || v.Labels.Stale || v.PauseReason != "waiting for review" {
		t.Fatalf("paused, not stale, with a reason: %+v %q", v.Labels, v.PauseReason)
	}
	v = must(a.UnpauseTask(ctx, "PROJ-32"))(t)
	if v.Labels.Paused || !v.Labels.Stale {
		t.Fatalf("unpaused old task is stale: %+v", v.Labels)
	}
}

// Rename: the new title goes into the event; another open task's title is refused, the same title adds no event.
func TestRenameTask(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	x := must(a.NewTask(ctx, "Tpyo", "", ""))(t).Task
	y := must(a.NewTask(ctx, "Other", "", ""))(t).Task
	if v := must(a.RenameTask(ctx, x.Key, "  Typo "))(t); v.Title != "Typo" {
		t.Fatalf("title %q", v.Title)
	}
	var ue *UsageError
	for _, title := range []string{"Other", " "} {
		if _, err := a.RenameTask(ctx, x.Key, title); !errors.As(err, &ue) {
			t.Fatalf("%q: usage error expected: %v", title, err)
		}
	}
	must(a.RenameTask(ctx, y.Key, "Other"))(t)
	if n := events(t, a, x.Key, "task.renamed") + events(t, a, y.Key, "task.renamed"); n != 1 {
		t.Fatalf("%d renames in history, want 1", n)
	}
}

// Board order: needs me, then closable, then stale; fresher first within each group.
func TestBoardOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a.store.Now = func() time.Time { return now }
	failTracker := false
	a.Runtime = &Runtime{TicketMove: func(context.Context, string, string, string) (bool, error) {
		if failTracker {
			return false, errors.New("tracker unavailable")
		}
		return true, nil
	}}
	start := func(key string) {
		must(a.NewTask(ctx, key, key, "work"))(t)
		must(a.StartTask(ctx, key))(t)
	}
	start("PROJ-41") // stale
	now = now.Add(6 * 24 * time.Hour)
	start("PROJ-42") // regular, older
	now = now.Add(time.Hour)
	start("PROJ-43") // regular, fresher
	must(a.AddSub(ctx, "PROJ-43", SubSpec{Suffix: "a", Title: "A", Route: "quick", Repo: gitRepo(t)}))(t)
	start("PROJ-44") // closable
	must(a.AddSub(ctx, "PROJ-44", SubSpec{Suffix: "a", Title: "A", Route: "quick", Repo: gitRepo(t)}))(t)
	must(a.MoveSub(ctx, "PROJ-44", "a", "Done", "done"))(t)
	failTracker = true
	start("PROJ-45") // needs me: the ticket was not moved

	var got []string
	for _, v := range must(a.Board(ctx, ScopeActive))(t).Tasks {
		got = append(got, v.Key)
	}
	if want := []string{"PROJ-45", "PROJ-44", "PROJ-41", "PROJ-43", "PROJ-42"}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}

// A task closed and quiet for archive_after leaves the board for the archive, newest first; reopening brings it back.
func TestArchive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	a.cfg.ArchiveAfter.Duration = 14 * 24 * time.Hour
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a.store.Now = func() time.Time { return now }
	keys := func(scope Scope) (out []string) {
		b := must(a.Board(ctx, scope))(t)
		for _, v := range b.Tasks {
			out = append(out, v.Key)
		}
		return append(out, fmt.Sprint(b.Archived))
	}
	for _, k := range []string{"PROJ-1", "PROJ-2", "PROJ-3"} {
		must(a.NewTask(ctx, k, k, "work"))(t)
	}
	must(a.CloseTask(ctx, "PROJ-1", "not needed"))(t)
	now = now.Add(24 * time.Hour)
	must(a.CloseTask(ctx, "PROJ-2", "not needed"))(t)
	now = now.Add(14 * 24 * time.Hour)
	must(a.CloseTask(ctx, "PROJ-3", "not needed"))(t)

	if got, want := keys(ScopeBoard), []string{"PROJ-3", "2"}; !slices.Equal(got, want) {
		t.Fatalf("board %v, want %v", got, want)
	}
	if got, want := keys(ScopeArchived), []string{"PROJ-2", "PROJ-1", "0"}; !slices.Equal(got, want) {
		t.Fatalf("archive %v, want %v", got, want)
	}
	must(a.ReopenTask(ctx, "PROJ-1"))(t)
	if got, want := keys(ScopeBoard), []string{"PROJ-1", "PROJ-3", "1"}; !slices.Equal(got, want) {
		t.Fatalf("after reopen %v, want %v", got, want)
	}
	a.cfg.ArchiveAfter.Duration = 0
	if got := keys(ScopeArchived); !slices.Equal(got, []string{"0"}) {
		t.Fatalf("archive_after = 0s keeps everything on the board: %v", got)
	}
}
