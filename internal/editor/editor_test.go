package editor

import (
	"errors"
	"slices"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/config"
)

func TestCommand(t *testing.T) {
	was := goos
	t.Cleanup(func() { goos = was })
	goos = "darwin"
	find := func(bundle string) (string, error) {
		if bundle == "com.jetbrains.goland" {
			return "/Applications/GoLand 2.app", nil
		}
		return "", errors.New("no")
	}
	goland := config.EditorPresets["goland"]
	cases := []struct {
		name string
		e    config.Editor
		file string
		line int
		want []string
	}{
		{"dir", goland, "", 0, []string{"/Applications/GoLand 2.app/Contents/MacOS/goland", "/w"}},
		{"file without line — the first", goland, "/w/a.go", 0, []string{"/Applications/GoLand 2.app/Contents/MacOS/goland", "/w", "--line", "1", "/w/a.go"}},
		{"own command from PATH", config.Editor{Dir: []string{"ed", "{dir}"}, File: []string{"ed", "{file}:{line}"}}, "/w/a.go", 7, []string{"ed", "/w/a.go:7"}},
	}
	for _, c := range cases {
		got, err := Command(c.e, "/w", c.file, c.line, find)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v; expected %q", c.name, got, err, c.want)
		}
	}
	if _, err := Command(config.EditorPresets["zed"], "/w", "", 0, find); err == nil {
		t.Error("IDE not installed: expected an error")
	}
}

// On Linux there are no app bundles: a preset runs its command from PATH with the same arguments.
func TestCommandLinux(t *testing.T) {
	was, wasLook := goos, lookPath
	t.Cleanup(func() { goos, lookPath = was, wasLook })
	goos = "linux"
	lookPath = func(name string) (string, error) {
		if name == "goland" {
			return "/usr/local/bin/goland", nil
		}
		return "", errors.New("not found")
	}
	got, err := Command(config.EditorPresets["goland"], "/w", "/w/a.go", 3, nil)
	if want := []string{"goland", "/w", "--line", "3", "/w/a.go"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v; expected %q", got, err, want)
	}
	if _, err := Command(config.EditorPresets["zed"], "/w", "", 0, nil); err == nil {
		t.Error("zed not in PATH: expected an error")
	}
	if Available(config.Editor{App: "x.y", Dir: []string{"x", "{dir}"}}) == nil {
		t.Error("an app editor without a command cannot start on Linux")
	}
}

func TestStartReportsFailure(t *testing.T) {
	if err := Start([]string{"sh", "-c", "echo no such path >&2; exit 1"}); err == nil || err.Error() != "sh: no such path" {
		t.Errorf("IDE CLI error: %v", err)
	}
	if err := Start([]string{"true"}); err != nil {
		t.Errorf("successful start: %v", err)
	}
}
