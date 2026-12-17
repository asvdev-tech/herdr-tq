package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
)

var omzSourceRe = regexp.MustCompile(`(?m)^\s*(source|\.)\s+\S*oh-my-zsh\.sh`)

var omzModeRe = regexp.MustCompile(`(?m)^\s*zstyle\s+['"]:omz:update['"]\s+mode\s+(\w+)`)

// omzPrompt reports that oh-my-zsh will ask about updating at shell start and stall the agent in a tab.
func omzPrompt(home string) bool {
	if _, err := os.Stat(filepath.Join(home, ".oh-my-zsh")); err != nil {
		return false
	}
	rc, err := os.ReadFile(filepath.Join(home, ".zshrc"))
	if err != nil {
		return false
	}
	// The setting works only if it comes before oh-my-zsh is sourced.
	if loc := omzSourceRe.FindIndex(rc); loc != nil {
		rc = rc[:loc[0]]
	}
	if regexp.MustCompile(`(?m)^\s*DISABLE_AUTO_UPDATE=["']?true`).Match(rc) {
		return false
	}
	m := omzModeRe.FindSubmatch(rc)
	return m == nil || string(m[1]) == "prompt"
}

// codexTrusts reports whether ~/.codex/config.toml has a trusted folder containing the worktrees.
func codexTrusts(home, dir string) bool {
	var cfg struct {
		Projects map[string]struct {
			TrustLevel string `toml:"trust_level"`
		} `toml:"projects"`
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	if _, err := toml.DecodeFile(filepath.Join(codexHome, "config.toml"), &cfg); err != nil {
		return false
	}
	for p, v := range cfg.Projects {
		if v.TrustLevel == "trusted" && (dir == p || strings.HasPrefix(dir, strings.TrimSuffix(p, "/")+"/")) {
			return true
		}
	}
	return false
}

func usesAgent(cfg config.Config, name string) bool {
	for pname := range cfg.Profiles {
		for _, r := range cfg.Routes {
			for _, st := range r {
				if agents.Uses(cfg.AgentFor(pname, st), name) {
					return true
				}
			}
		}
	}
	return false
}
