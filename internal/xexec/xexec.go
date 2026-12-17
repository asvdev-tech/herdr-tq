// Package xexec runs external commands (git, hc, herdr-app, adapters) with a readable error.
package xexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Error: Msg is the command's stderr, or stdout if stderr is empty.
type Error struct {
	Cmd    string
	Code   int // -1 — the command did not start or was interrupted
	Msg    string
	Stdout []byte
	Err    error
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v: %s", e.Cmd, e.Err, e.Msg) }
func (e *Error) Unwrap() error { return e.Err }

// Run runs name in dir (empty — the current one) and returns trimmed stdout.
func Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	return RunInput(ctx, dir, nil, name, args...)
}

func RunInput(ctx context.Context, dir string, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		code := -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
		return nil, &Error{Cmd: strings.Join(append([]string{name}, args...), " "), Code: code, Msg: msg, Stdout: bytes.TrimSpace(stdout.Bytes()), Err: err}
	}
	return bytes.TrimSpace(stdout.Bytes()), nil
}

func Git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := Run(ctx, dir, "git", args...)
	return string(out), err
}
