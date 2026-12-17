package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pushRepo is a clone with its own origin: tests do not push to the shared template origin.
func pushRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	origin, repo := filepath.Join(root, "origin.git"), filepath.Join(root, "svc")
	git(t, "", "init", "-q", "--bare", "-b", "main", origin)
	git(t, "", "clone", "-q", origin, repo)
	git(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	git(t, repo, "push", "-q", "origin", "HEAD:main")
	git(t, repo, "remote", "set-head", "origin", "main")
	return repo
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// A push stage accepts a success report only when the worktree HEAD is on the server's default branch,
// and records it: the release is looked up by it.
func TestPushStageRecordsCommit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	repo := pushRepo(t)
	s := h.sub("PROJ-76", SubSpec{Suffix: "a", Route: "direct", Repo: repo})
	s.move("Push")
	agent := s.start()
	wt := agent.Worktree
	os.WriteFile(filepath.Join(wt, "f.go"), []byte("package x"), 0o644)
	git(t, wt, "add", "f.go")
	run, cwd := agent.where()
	report := func(commit string) error {
		_, err := h.a.Report(h.ctx, run, cwd, "success", "pushed", commit)
		return err
	}
	var ue *UsageError
	if err := report(""); !errors.As(err, &ue) || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("uncommitted: %v", err)
	}
	git(t, wt, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "f")
	if err := report(""); !errors.As(err, &ue) || !strings.Contains(err.Error(), "is not in origin/main") {
		t.Fatalf("not pushed: %v", err)
	}
	git(t, wt, "push", "-q", "origin", "HEAD:main")
	if err := report(""); err != nil {
		t.Fatal(err)
	}
	head := git(t, wt, "rev-parse", "HEAD")
	if v := s.view(); v.Stage != "Release" {
		t.Fatalf("after the push, waiting for release, got %s", v.Stage)
	}
	targets := must(h.a.WatchTargets(h.ctx))(t)
	var got []string
	for _, tg := range targets {
		for _, ws := range tg.Subs {
			for _, c := range ws.Commits {
				got = append(got, ws.Suffix+" "+c.SHA+" "+c.Branch)
			}
		}
	}
	if len(got) != 1 || got[0] != "a "+head+" main" || h.events("PROJ-76", "commit.pushed") != 1 {
		t.Fatalf("commit for the release: %v", got)
	}
}

// --commit: the commit was pushed from elsewhere and must be on the server too. Refused outside a push stage.
func TestPushStageExplicitCommit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	repo := pushRepo(t)
	s := h.sub("PROJ-77", SubSpec{Suffix: "a", Route: "direct", Repo: repo})
	s.move("Dev")
	dev := s.start()
	run, cwd := dev.where()
	if _, err := h.a.Report(h.ctx, run, cwd, "success", "x", "abc"); err == nil || !strings.Contains(err.Error(), "--commit") {
		t.Fatalf("--commit outside a push stage: %v", err)
	}
	s.move("Push")
	push := s.start()
	run, cwd = push.where()
	other := git(t, repo, "rev-parse", "HEAD")
	if _, err := h.a.Report(h.ctx, run, cwd, "success", "x", other); err != nil {
		t.Fatal(err)
	}
	c := must(h.a.WatchTargets(h.ctx))(t)[0].Subs[0].Commits
	if len(c) != 1 || c[0].SHA != other {
		t.Fatalf("commit from --commit: %+v", c)
	}
}

// fakeGit — git without git: the app's push and cleanup logic checked on its own.
type fakeGit struct {
	dir    string
	pushed string // commit Pushed reports; empty — "not pushed"
}

func (f *fakeGit) Worktree(_ context.Context, _, _, branch string) (string, error) {
	path := filepath.Join(f.dir, branch)
	return path, os.MkdirAll(path, 0o755)
}
func (f *fakeGit) Unsaved(context.Context, string) (string, error)      { return "", nil }
func (f *fakeGit) RemoveWorktree(context.Context, string, string) error { return nil }
func (f *fakeGit) Pushed(context.Context, string, string) (string, string, string, error) {
	if f.pushed == "" {
		return "", "", "", errors.New("not on the server")
	}
	return "git@example.com:team/svc.git", f.pushed, "main", nil
}

func TestPushStageWithFakeGit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	g := &fakeGit{dir: t.TempDir()}
	h.a.Runtime.Git = g
	s := h.sub("PROJ-78", SubSpec{Suffix: "a", Route: "direct", Repo: h.repo()})
	s.move("Push")
	run, cwd := s.start().where()
	if _, err := h.a.Report(h.ctx, run, cwd, "success", "pushed", ""); err == nil {
		t.Fatal("not pushed — the report is refused")
	}
	g.pushed = "abc123"
	must(h.a.Report(h.ctx, run, cwd, "success", "pushed", ""))(t)
	if c := must(h.a.WatchTargets(h.ctx))(t)[0].Subs[0].Commits; len(c) != 1 || c[0].SHA != "abc123" {
		t.Fatalf("commit for the release: %+v", c)
	}
}
