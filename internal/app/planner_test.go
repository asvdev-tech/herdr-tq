package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/store"
)

// Task session: a second click leads to the open tab; "Close agent" closes its workspace and cleans up after
// closed subtasks, leaving agents of active subtasks alone.
func TestTaskSessionReusedAndStopped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, a, fx := h.ctx, h.a, h.fx
	fx.dead = map[string]bool{}
	must(a.NewTask(ctx, "X", "PROJ-20", ""))(t)

	first := must(a.StartPlanner(ctx, "PROJ-20", false))(t)
	if fx.started[0].Folder != filepath.Join(a.cfg.TasksDir, "PROJ-20") {
		t.Fatalf("the session runs in the task folder: %+v", fx.started[0])
	}
	again := must(a.StartPlanner(ctx, "PROJ-20", false))(t)
	if !again.Reused || again.Terminal != first.Terminal || len(fx.started) != 1 {
		t.Fatalf("an open session is reused: %+v %+v", first, again)
	}
	if tab := h.card("PROJ-20").SessionTab; tab != first.Terminal {
		t.Fatalf("the board sees the task session: %q", tab)
	}

	wt := map[string]string{}
	for _, s := range []string{"a", "b", "c"} {
		wt[s] = h.inDev("PROJ-20", SubSpec{Suffix: s, Route: "image"}).start().Worktree
	}
	fx.manual = map[string][]string{wt["a"]: {"ta"}, wt["b"]: {"tb"}, wt["c"]: {"tc"}}
	must(a.MoveSub(ctx, "PROJ-20", "a", "Done", "done"))(t)
	must(a.MoveSub(ctx, "PROJ-20", "c", "Done", "done"))(t)
	os.WriteFile(filepath.Join(wt["c"], "draft.txt"), []byte("x"), 0o644)

	res := must(a.StopTask(ctx, "PROJ-20"))(t)
	if !slices.Equal(fx.spaces, []string{first.Terminal}) || !slices.Contains(fx.closed, "ta") {
		t.Fatalf("the session workspace and the closed subtask's agent are closed: %v %v", fx.spaces, fx.closed)
	}
	if slices.Contains(fx.closed, "tb") || slices.Contains(fx.closed, "tc") {
		t.Fatalf("the active subtask's agent and the agent with unsaved work stay: %v", fx.closed)
	}
	if !slices.Equal(res.Worktrees, []string{wt["a"]}) || dirExists(wt["a"]) || !dirExists(wt["b"]) || !dirExists(wt["c"]) {
		t.Fatalf("only the clean worktree of the closed subtask is removed: %+v", res)
	}
	if len(res.Kept) != 1 || !strings.HasPrefix(res.Kept[0], "c: ") {
		t.Fatalf("unsaved work is reported: %v", res.Kept)
	}
	if tab := h.card("PROJ-20").SessionTab; tab != "" {
		t.Fatalf("a closed session is unlinked from the task: %q", tab)
	}

	fx.dead[first.Terminal] = true
	next := must(a.StartPlanner(ctx, "PROJ-20", false))(t)
	if next.Reused {
		t.Fatalf("a closed session is not reused: %+v", next)
	}
	fx.spaceOf[next.Terminal] = "foreign"
	if again := must(a.StartPlanner(ctx, "PROJ-20", false))(t); again.Reused {
		t.Fatalf("a foreign tab took the terminal address, so it is no longer the task session: %+v", again)
	}
}

// The session gets the profile's session_dirs and subtask clones outside them; session_dirs and --trust clones are trusted.
func TestSessionDirs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	root := t.TempDir()
	inside, outside, trustedRepo := filepath.Join(root, "code", "svc"), filepath.Join(root, "other"), filepath.Join(root, "trusted")
	p := a.cfg.Profiles["work"]
	p.SessionDirs = []string{filepath.Join(root, "code")}
	a.cfg.Profiles["work"] = p
	must(a.NewTask(ctx, "X", "PROJ-21", "work"))(t)
	v := must(a.Show(ctx, "PROJ-21"))(t)
	a.store.Write(ctx, func(tx *store.Tx) error { return tx.TrustRepo(trustedRepo) })
	subs := []SubView{{Repo: inside}, {Repo: outside}, {Repo: trustedRepo}, {Repo: outside}}
	dirs, trusted := a.sessionDirs(ctx, v.Profile, subs)
	if !slices.Equal(dirs, []string{filepath.Join(root, "code"), outside, trustedRepo}) {
		t.Fatalf("session dirs: %v", dirs)
	}
	if !slices.Equal(trusted, []string{filepath.Join(root, "code"), trustedRepo}) {
		t.Fatalf("trusted: %v", trusted)
	}
}
