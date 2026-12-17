// Package editor opens subtask worktrees and files in an IDE using commands from the config.
package editor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/xexec"
)

// startGrace bounds the wait for an IDE CLI error: wrappers hand the path to a running IDE and exit,
// but the JetBrains launcher becomes the IDE itself when none runs and never exits.
const startGrace = 3 * time.Second

const maxStderr = 4 << 10

// Command opens dir, or file in it; line < 1 means the first line.
func Command(e config.Editor, dir, file string, line int, findApp func(bundle string) (string, error)) ([]string, error) {
	tpl := e.Dir
	if file != "" {
		tpl = e.File
	}
	if line < 1 {
		line = 1
	}
	r := strings.NewReplacer("{dir}", dir, "{file}", file, "{line}", strconv.Itoa(line))
	argv := make([]string, len(tpl))
	for i, a := range tpl {
		argv[i] = r.Replace(a)
	}
	if e.App != "" {
		exe, err := locate(e, findApp, argv[0])
		if err != nil {
			return nil, err
		}
		argv[0] = exe
	}
	return argv, nil
}

// Replaced in tests.
var (
	goos     = runtime.GOOS
	lookPath = exec.LookPath
)

// locate finds an App editor: a file inside its bundle on macOS, its Command from PATH elsewhere.
func locate(e config.Editor, findApp func(bundle string) (string, error), inBundle string) (string, error) {
	if goos == "darwin" {
		app, err := findApp(e.App)
		if err != nil {
			return "", err
		}
		return filepath.Join(app, inBundle), nil
	}
	if e.Command == "" {
		return "", i18n.Errorf("IDE %s has no command for this system: give it dir and file in [editors]", e.App)
	}
	if _, err := lookPath(e.Command); err != nil {
		return "", i18n.Errorf("%s is not in PATH", e.Command)
	}
	return e.Command, nil
}

// Available reports why the IDE cannot be started here, or nil.
func Available(e config.Editor) error {
	if e.App == "" {
		return nil
	}
	_, err := locate(e, FindApp, "")
	return err
}

// FindApp locates the app with this bundle id via the Spotlight index.
func FindApp(bundle string) (string, error) {
	out, err := xexec.Run(context.Background(), "", "mdfind", fmt.Sprintf("kMDItemCFBundleIdentifier == '%s'", bundle))
	if err != nil {
		return "", err
	}
	for _, p := range strings.Split(string(out), "\n") {
		if strings.HasSuffix(p, ".app") {
			return p, nil
		}
	}
	return "", i18n.Errorf("app %s is not installed", bundle)
}

// Start detaches the IDE from tq: the board and the agent do not wait for it to close.
func Start(argv []string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// stderr goes to a file, not a pipe: after tq exits, an IDE writing to a closed pipe would get SIGPIPE.
	stderr, err := os.CreateTemp("", "tq-editor-*")
	if err != nil {
		return err
	}
	defer stderr.Close()
	os.Remove(stderr.Name())
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", argv[0], err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			msg, _ := io.ReadAll(io.NewSectionReader(stderr, 0, maxStderr))
			return fmt.Errorf("%s: %s", filepath.Base(argv[0]), strings.TrimSpace(string(msg)))
		}
		return err
	case <-time.After(startGrace):
		return nil
	}
}
