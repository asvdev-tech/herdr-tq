package agents

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func sh(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

func TestWorktree(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	sh(t, root, "git", "init", "-q", "-b", "master", origin)
	sh(t, origin, "git", "commit", "-q", "--allow-empty", "-m", "init")
	repo := filepath.Join(root, "backend")
	sh(t, root, "git", "clone", "-q", origin, repo)

	dir := filepath.Join(root, "worktrees")
	path, err := Worktree(ctx, repo, dir, "PROJ-1-a")
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "backend", "PROJ-1-a") {
		t.Fatalf("path: %s", path)
	}
	out, _ := exec.Command("git", "-C", path, "branch", "--show-current").Output()
	if string(out) != "PROJ-1-a\n" {
		t.Fatalf("branch: %q", out)
	}
	if again, err := Worktree(ctx, repo, dir, "PROJ-1-a"); err != nil || again != path {
		t.Fatalf("a repeat must return the same worktree: %s %v", again, err)
	}
	if _, err := Worktree(ctx, root, dir, "x"); err == nil {
		t.Error("a non-git dir must give an error")
	}
}
