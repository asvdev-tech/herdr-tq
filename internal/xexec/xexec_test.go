package xexec

import (
	"context"
	"errors"
	"testing"
)

func TestRun(t *testing.T) {
	ctx := context.Background()
	if out, err := Run(ctx, "", "sh", "-c", "printf '  ok \\n'"); err != nil || string(out) != "ok" {
		t.Fatalf("stdout trimmed: %q %v", out, err)
	}
	if out, err := Run(ctx, t.TempDir(), "sh", "-c", "basename \"$PWD\""); err != nil || len(out) == 0 {
		t.Fatalf("dir: %q %v", out, err)
	}

	cases := []struct {
		name, script, msg string
		code              int
	}{
		{"error text from stderr", "echo out; echo ' err ' >&2; exit 3", "err", 3},
		{"empty stderr — from stdout", "echo ' out '; exit 4", "out", 4},
	}
	for _, tc := range cases {
		_, err := Run(ctx, "", "sh", "-c", tc.script)
		var xe *Error
		if !errors.As(err, &xe) || xe.Code != tc.code || xe.Msg != tc.msg {
			t.Errorf("%s: %+v", tc.name, err)
		}
	}
	_, err := Run(ctx, "", "no-such-binary-tq")
	var xe *Error
	if !errors.As(err, &xe) || xe.Code != -1 {
		t.Errorf("command did not start — code -1: %+v", err)
	}
}
