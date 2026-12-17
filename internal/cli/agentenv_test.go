package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOmzPrompt(t *testing.T) {
	home := t.TempDir()
	if omzPrompt(home) {
		t.Fatal("no question without oh-my-zsh")
	}
	if err := os.Mkdir(filepath.Join(home, ".oh-my-zsh"), 0o755); err != nil {
		t.Fatal(err)
	}
	rc := filepath.Join(home, ".zshrc")
	for body, want := range map[string]bool{
		"plugins=(git)\n":                                            true,
		"zstyle ':omz:update' mode prompt\n":                         true,
		"zstyle ':omz:update' mode auto\n":                           false,
		"source $ZSH/oh-my-zsh.sh\nzstyle ':omz:update' mode auto\n": true,
		"zstyle ':omz:update' mode auto\nsource $ZSH/oh-my-zsh.sh\n": false,
		"zstyle \":omz:update\" mode disabled\n":                     false,
		"DISABLE_AUTO_UPDATE=\"true\"\nplugins=(git)\n":              false,
	} {
		if err := os.WriteFile(rc, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := omzPrompt(home); got != want {
			t.Errorf("%q: %v, expected %v", body, got, want)
		}
	}
}

func TestCodexTrusts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[projects.\"/Users/me\"]\ntrust_level = \"trusted\"\n[projects.\"/Users/me2/x\"]\ntrust_level = \"untrusted\"\n"
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if !codexTrusts(home, "/Users/me/.herdr/worktrees") || codexTrusts(home, "/Users/me2/x/wt") || codexTrusts(home, "/Users/meX/wt") {
		t.Fatal("trust must be inherited only from a trusted parent folder")
	}
}
