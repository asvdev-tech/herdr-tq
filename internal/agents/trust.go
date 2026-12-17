package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// TrustClaudeFolder sets hasTrustDialogAccepted in Claude's config. A race with Claude's own writes is
// ignored: a lost mark only brings back the usual dialog.
func TrustClaudeFolder(folder string) error {
	paths, err := claudeConfigs()
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := TrustIn(path, folder); err != nil {
			return err
		}
	}
	return nil
}

// A wrapper around claude may set CLAUDE_CONFIG_DIR=~/.claude unseen by tq, so without the variable
// the mark goes to both known places that exist.
func claudeConfigs() ([]string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return []string{filepath.Join(dir, ".claude.json")}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range []string{filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude", ".claude.json")} {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, errors.New(i18n.T("no Claude config: neither ~/.claude.json nor ~/.claude/.claude.json"))
	}
	return out, nil
}

func TrustIn(path, folder string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	projects, _ := cfg["projects"].(map[string]any)
	if projects == nil {
		projects = map[string]any{}
		cfg["projects"] = projects
	}
	p, _ := projects[folder].(map[string]any)
	if p == nil {
		p = map[string]any{}
		projects[folder] = p
	}
	if p["hasTrustDialogAccepted"] == true {
		return nil
	}
	p["hasTrustDialogAccepted"] = true
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tq.tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ClaudeTrusts — Claude already trusts folder or one of its parents: the person answered the dialog there.
func ClaudeTrusts(folder string) bool {
	paths, err := claudeConfigs()
	if err != nil {
		return false
	}
	for _, path := range paths {
		if TrustedIn(path, folder) {
			return true
		}
	}
	return false
}

func TrustedIn(path, folder string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var cfg struct {
		Projects map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return false
	}
	for dir := filepath.Clean(folder); ; dir = filepath.Dir(dir) {
		if cfg.Projects[dir].Trusted {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}
