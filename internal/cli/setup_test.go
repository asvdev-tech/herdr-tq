package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/config"
)

func TestInstallModAndConfig(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "herdr-app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "keys.json"), []byte(`{"global":{"cmd-p":"mod.open:picker"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_APP_HOME", app)
	t.Setenv("HOME", dir)
	paths := config.Paths{Config: filepath.Join(dir, "tq", "config.toml"), Data: filepath.Join(dir, "data")}

	var out strings.Builder
	runSetup(paths, "", &out)
	if !strings.Contains(out.String(), "config created") || !strings.Contains(out.String(), "board mod installed") {
		t.Fatalf("setup output:\n%s", out.String())
	}
	// The board runs tq by the path setup recorded, wherever go install or brew put it.
	if b, err := os.ReadFile(filepath.Join(dir, ".config", "tq", "bin")); err != nil {
		t.Errorf("tq path for the board not recorded: %v", err)
	} else if _, err := os.Stat(strings.TrimSpace(string(b))); err != nil {
		t.Errorf("recorded tq path does not exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "skills", "tq", "references", "adapters.md")); err != nil {
		t.Errorf("adapter contract not installed next to the skill: %v", err)
	}
	for _, name := range []string{"tq"} {
		if _, err := os.Stat(filepath.Join(dir, ".claude", "skills", name, "SKILL.md")); err != nil {
			t.Errorf("skill %s not visible to Claude: %v", name, err)
		}
	}
	for _, f := range []string{"main.js", "mod.json"} {
		if _, err := os.Stat(filepath.Join(app, "mods", "tq-board", f)); err != nil {
			t.Errorf("no %s: %v", f, err)
		}
	}

	if keys, _ := os.ReadFile(filepath.Join(app, "keys.json")); !strings.Contains(string(keys), `"cmd-shift-b": "mod.open:tq-board"`) ||
		!strings.Contains(string(keys), "mod.open:picker") {
		t.Errorf("board hotkey not bound or others overwritten: %s", keys)
	}

	out.Reset()
	runSetup(paths, "", &out)
	if !strings.Contains(out.String(), "config already exists") {
		t.Errorf("repeated setup must leave the config alone:\n%s", out.String())
	}

	// A symlink is a development copy; setup does not overwrite it.
	mods := filepath.Join(app, "mods", "tq-board")
	os.RemoveAll(mods)
	src := t.TempDir()
	if err := os.Symlink(src, mods); err != nil {
		t.Fatal(err)
	}
	if _, linked, _, err := installMod(); err != nil || !linked {
		t.Errorf("symlink: %v %v", linked, err)
	}
}

func TestInstallModWithoutHerdrApp(t *testing.T) {
	t.Setenv("HERDR_APP_HOME", filepath.Join(t.TempDir(), "nope"))
	if _, _, _, err := installMod(); err == nil || !strings.Contains(err.Error(), "Herdr app not found") {
		t.Errorf("expected a clear error: %v", err)
	}
}

// An agent silently misses a misspelled skill, so setup names them; tq's own and plugin skills do not count.
func TestMissingSkills(t *testing.T) {
	home := t.TempDir()
	for _, p := range []string{".agents/skills/team-dev", ".claude/skills/team-ci"} {
		os.MkdirAll(filepath.Join(home, p), 0o755)
		os.WriteFile(filepath.Join(home, p, "SKILL.md"), []byte("x"), 0o644)
	}
	cfg := config.Config{
		SkillAddons: map[string][]string{"tq/dev": {"team-dev", "tema-dev"}, "tq/open-pr": {"plugin:deslop"}},
		Profiles: map[string]config.Profile{"work": {
			Skills:      map[string]string{"Dev": "tq/dev", "on_ci": "team-ci"},
			SkillAddons: map[string][]string{"tq/ci": {"tema-dev", "nope"}},
		}},
	}
	if got := missingSkills(cfg, home); !slices.Equal(got, []string{"nope", "tema-dev"}) {
		t.Fatalf("expected nope and tema-dev: %v", got)
	}
}

// A custom example yields a config with the example key that later upgrades use;
// an external adapter command missing from PATH is an install problem.
func TestSetupFromExample(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "herdr-app"), 0o755)
	t.Setenv("HERDR_APP_HOME", filepath.Join(dir, "herdr-app"))
	t.Setenv("HOME", dir)
	from := filepath.Join(dir, "company.toml")
	os.WriteFile(from, append(config.Example(), []byte("\n[adapters]\nprs = [\"tq-company-nope\", \"prs\"]\n")...), 0o644)
	paths := config.Paths{Config: filepath.Join(dir, "tq", "config.toml"), Data: filepath.Join(dir, "data")}
	var out strings.Builder
	if runSetup(paths, from, &out) || !strings.Contains(out.String(), "✗ adapter prs: tq-company-nope prs") {
		t.Fatalf("an adapter whose command is not in PATH is a problem:\n%s", out.String())
	}
	cfg, err := config.Load(paths.Config)
	if err != nil || cfg.Example != from {
		t.Fatalf("a config from an example remembers it: %q %v", cfg.Example, err)
	}
}
