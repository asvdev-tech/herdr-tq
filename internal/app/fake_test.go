package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/agents"
)

// fakeExec behaves like hc: a terminal exists only if opened (Start or manual) and not closed; hc get fails
// on an empty, unknown or closed address. dead: the agent exited, the tab stayed.
type fakeExec struct {
	dead              map[string]bool
	gone              map[string]bool // closed tabs
	startErr, sendErr error
	manual            map[string][]string // agent tabs by directory opened outside tq
	started           []agents.Spec
	sent              map[string][]string
	closed            []string
	spaces            []string          // terminals whose whole workspaces were closed
	spaceOf           map[string]string // terminal workspace as hc sees it
}

func (f *fakeExec) Agents(context.Context) (map[string][]string, error) { return f.manual, nil }

func (f *fakeExec) FindSession(_ context.Context, session string) (agents.Handle, bool) {
	for i, s := range f.started {
		term := "t" + strconv.Itoa(i+1)
		if session != "" && s.Session == session && f.known(term) == nil && !f.dead[term] {
			return agents.Handle{Terminal: term, Space: f.spaceOf[term]}, true
		}
	}
	return agents.Handle{}, false
}

func (f *fakeExec) kill(term string) {
	if f.gone == nil {
		f.gone = map[string]bool{}
	}
	f.gone[term] = true
}

func (f *fakeExec) Close(_ context.Context, term string) error {
	f.closed = append(f.closed, term)
	f.kill(term)
	return nil
}

func (f *fakeExec) CloseSpace(_ context.Context, term string) error {
	f.spaces = append(f.spaces, term)
	for t, sp := range f.spaceOf {
		if sp == f.spaceOf[term] {
			f.kill(t)
		}
	}
	f.kill(term)
	return nil
}

// known: whether anyone opened this terminal; otherwise hc get fails.
func (f *fakeExec) known(term string) error {
	if f.gone[term] {
		return fmt.Errorf("hc get %s: no such terminal", term)
	}
	if _, ok := f.spaceOf[term]; ok {
		return nil
	}
	for _, terms := range f.manual {
		if slices.Contains(terms, term) {
			return nil
		}
	}
	if term == "" {
		return errors.New("hc get: no terminal")
	}
	return fmt.Errorf("hc get %s: no such terminal", term)
}

func (f *fakeExec) Start(_ context.Context, s agents.Spec) (agents.Handle, error) {
	if f.startErr != nil {
		return agents.Handle{}, f.startErr
	}
	f.started = append(f.started, s)
	space := s.Space
	if space == "" {
		space = "space-" + strconv.Itoa(len(f.started))
	}
	term := "t" + strconv.Itoa(len(f.started))
	if f.spaceOf == nil {
		f.spaceOf = map[string]string{}
	}
	f.spaceOf[term] = space
	return agents.Handle{Terminal: term, Space: space}, nil
}

func (f *fakeExec) Send(_ context.Context, term, text string) error {
	if f.sendErr != nil {
		return f.sendErr
	}
	if err := f.known(term); err != nil || f.dead[term] {
		return fmt.Errorf("hc send %s: terminal is gone", term)
	}
	if f.sent == nil {
		f.sent = map[string][]string{}
	}
	f.sent[term] = append(f.sent[term], text)
	return nil
}

func (f *fakeExec) State(_ context.Context, term string) (agents.State, error) {
	if err := f.known(term); err != nil {
		return agents.State{}, err
	}
	return agents.State{Live: !f.dead[term], Space: f.spaceOf[term]}, nil
}

func gitRepo(t testing.TB) string { return gitRepoNamed(t, "backend") }

// gitRepoNamed is a clone with a one-commit origin. It is built once per package and copied without git:
// spawning processes is costly here, and tests only read origin.
func gitRepoNamed(t testing.TB, name string) string {
	t.Helper()
	tmpl, err := repoTemplate()
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(repo, os.DirFS(tmpl)); err != nil {
		t.Fatal(err)
	}
	return repo
}

var repoTemplate = sync.OnceValues(func() (string, error) {
	root, err := os.MkdirTemp("", "tq-app-test-")
	if err != nil {
		return "", err
	}
	origin, repo := filepath.Join(root, "origin"), filepath.Join(root, "clone")
	for _, args := range [][]string{
		{"git", "init", "-q", "-b", "master", origin},
		{"git", "-C", origin, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"git", "clone", "-q", origin, repo},
	} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%v: %s", args, out)
		}
	}
	return repo, nil
})

// stateExec reports the given agent state in any open tab.
type stateExec struct {
	fakeExec
	state agents.State
}

func (s *stateExec) State(_ context.Context, term string) (agents.State, error) {
	if err := s.known(term); err != nil {
		return agents.State{}, err
	}
	return s.state, nil
}

// deadExec: the agent in any tab has already exited.
type deadExec struct{ fakeExec }

func (d *deadExec) State(_ context.Context, term string) (agents.State, error) {
	return agents.State{}, d.known(term)
}

// slowExec: the tab opens during a watcher pass; the run is recorded but has no terminal yet.
type slowExec struct {
	fakeExec
	during func()
}

func (s *slowExec) Start(ctx context.Context, sp agents.Spec) (agents.Handle, error) {
	s.during()
	return s.fakeExec.Start(ctx, sp)
}
