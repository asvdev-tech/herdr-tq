package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTrustClaudeFolder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, ".claude.json")
	orig := `{"numStartups": 5, "projects": {"/a": {"hasTrustDialogAccepted": true, "x": 1}}}`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := TrustClaudeFolder("/wt/b"); err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		NumStartups int                       `json:"numStartups"`
		Projects    map[string]map[string]any `json:"projects"`
	}
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.NumStartups != 5 || cfg.Projects["/a"]["x"] != float64(1) || cfg.Projects["/wt/b"]["hasTrustDialogAccepted"] != true {
		t.Fatalf("other settings must stay and the new folder must become trusted: %s", raw)
	}
}

// Without CLAUDE_CONFIG_DIR the mark goes to both known configs: a wrapper may run Claude with ~/.claude.
func TestTrustBothConfigs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	paths := []string{filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude", ".claude.json")}
	for _, p := range paths {
		os.WriteFile(p, []byte(`{}`), 0o600)
	}
	if err := TrustClaudeFolder("/code"); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		raw, _ := os.ReadFile(p)
		var cfg struct{ Projects map[string]map[string]any }
		json.Unmarshal(raw, &cfg)
		if cfg.Projects["/code"]["hasTrustDialogAccepted"] != true {
			t.Fatalf("%s: no mark: %s", p, raw)
		}
	}
}

func TestTrustedInParents(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude.json")
	os.WriteFile(path, []byte(`{"projects":{"/src":{"hasTrustDialogAccepted":true},"/other":{}}}`), 0o600)
	for folder, want := range map[string]bool{"/src": true, "/src/svc/wt": true, "/other/x": false, "/": false} {
		if got := TrustedIn(path, folder); got != want {
			t.Errorf("%s: %v", folder, got)
		}
	}
}
