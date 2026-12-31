package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/agents"
)

var errOffline = errors.New("test: external services are unavailable")

// TestMain cuts tests off the developer's machine: launchd, systemd, IDE and the global git config.
// User directories are redirected by isolate.
func TestMain(m *testing.M) {
	newExec = func() agents.Executor { return offlineExec{} }
	launchctl = func(args ...string) ([]byte, error) {
		launchctlCalls = append(launchctlCalls, args)
		return nil, nil
	}
	systemctl = func(args ...string) ([]byte, error) {
		systemctlCalls = append(systemctlCalls, args)
		return nil, nil
	}
	startEditor = func([]string) error { return errOffline }
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}

// launchctlCalls and systemctlCalls are what tq would have asked the scheduler for.
var launchctlCalls, systemctlCalls [][]string

// onOS makes tq act as on another platform for one test.
func onOS(t *testing.T, name string) {
	was := goos
	goos = name
	t.Cleanup(func() { goos = was })
}

// isolate points the home directories tq touches into dir: Claude config, Herdr app, Codex.
func isolate(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, ".claude"))
	t.Setenv("HERDR_APP_HOME", filepath.Join(dir, "herdr-app"))
	t.Setenv("CODEX_HOME", filepath.Join(dir, ".codex"))
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude", ".claude.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
}

type offlineExec struct{}

func (offlineExec) Start(context.Context, agents.Spec) (agents.Handle, error) {
	return agents.Handle{}, errOffline
}
func (offlineExec) Send(context.Context, string, string) error { return errOffline }
func (offlineExec) State(context.Context, string) (agents.State, error) {
	return agents.State{}, errOffline
}
func (offlineExec) Close(context.Context, string) error      { return errOffline }
func (offlineExec) CloseSpace(context.Context, string) error { return errOffline }
func (offlineExec) Agents(context.Context) (map[string][]string, error) {
	return nil, errOffline
}
func (offlineExec) FindSession(context.Context, string) (agents.Handle, bool) {
	return agents.Handle{}, false
}
