package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if !errors.Is(err, ErrNoConfig) || !strings.Contains(err.Error(), "tq init") {
		t.Fatalf("expected ErrNoConfig with a hint: %v", err)
	}
}

// The builtin example loads and carries no company's internal addresses or commands.
func TestExampleIsValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if created, err := Init(path, false, ""); err != nil || !created {
		t.Fatalf("init: %v %v", created, err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StaleAfter.Duration != 5*24*time.Hour || cfg.DefaultCheckFor("personal") != "service" || cfg.DefaultRoute != "feature" {
		t.Errorf("example: %+v", cfg)
	}
	if !cfg.Routes["feature"].Requires("check") || cfg.Routes["quick"].Requires("check") {
		t.Error("only the route with observation should require a check")
	}
	if created, _ := Init(path, false, ""); created {
		t.Error("init overwrote an existing config")
	}
}

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const minimal = `
default_profile = "work"
default_route = "quick"
[profiles.work]
agent = ["claude"]
[routes]
quick = [{stage = "Todo", handler = "human"}, {stage = "Done", handler = "terminal"}]
`

func TestLoadMinimal(t *testing.T) {
	cfg, err := Load(write(t, "stale_after = \"3d\"\n"+minimal))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StaleAfter.Duration != 3*24*time.Hour || cfg.Watch.Every.Duration != time.Minute || cfg.Watch.PRsEvery.Duration != 5*time.Minute {
		t.Errorf("durations: %v %+v", cfg.StaleAfter, cfg.Watch)
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]string{
		"no routes":            "default_profile = \"w\"\ndefault_route = \"x\"\n[profiles.w]\n",
		"route without an end": minimal + "bad = [{stage = \"Todo\", handler = \"human\"}, {stage = \"Dev\", handler = \"agent\"}]\n",
		"unknown check":        "default_check = \"nope\"\n" + minimal,
		"check without by":     minimal + "[checks.x]\ntitle = \"x\"\ntext = \"x\"\n",
		"unknown IDE":          "editor = \"vim\"\n" + minimal,
		"IDE without file cmd": minimal + "[editors.vim]\ndir = [\"vim\", \"{dir}\"]\n",
	}
	for name, body := range cases {
		if _, err := Load(write(t, body)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAgentsByNameAndPerStage(t *testing.T) {
	base := `
default_profile = "work"
default_route = "r"
[agents]
claude = ["claude"]
codex = ["codex"]
[profiles.work]
agent = "claude"
[profiles.old]
agent = ["corp", "ai", "claude"]
[routes]
r = [
  {stage = "Dev", handler = "agent"},
  {stage = "Self-review", handler = "agent"},
  {stage = "Test", handler = "agent", continue = "Dev"},
  {stage = "Done", handler = "terminal"},
]
`
	cfg, err := Load(write(t, base+"[profiles.work.agents]\nSelf-review = \"codex\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Routes["r"]
	if got := cfg.AgentFor("work", r[1]); len(got) != 1 || got[0] != "codex" {
		t.Errorf("review in profile work is codex: %v", got)
	}
	if got := cfg.AgentFor("work", r[0]); got[0] != "claude" {
		t.Errorf("Dev uses the profile agent: %v", got)
	}
	if got := cfg.AgentFor("old", r[0]); len(got) != 3 {
		t.Errorf("a whole command still works: %v", got)
	}
	for body, want := range map[string]string{
		"[profiles.work.agents]\nTest = \"codex\"\n": "continues the session of Dev",
		"[profiles.work.agents]\nNope = \"codex\"\n": "stage \"Nope\" is in no route",
		"[profiles.work.agents]\nDev = \"gemini\"\n": "agent \"gemini\" is not in",
	} {
		if _, err := Load(write(t, base+body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, expected %q", body, err, want)
		}
	}
}

func TestEditorsPresetsAndMine(t *testing.T) {
	cfg, err := Load(write(t, "editor = \"vim\"\n"+minimal+"[editors.vim]\ndir = [\"vim\", \"{dir}\"]\nfile = [\"vim\", \"+{line}\", \"{file}\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Editors["goland"]; !ok || cfg.Editors["vim"].File[1] != "+{line}" {
		t.Errorf("presets and my own IDE: %+v", cfg.Editors)
	}
}

// [profiles.*.skills] swaps stage and wake-up skills, but only a route that enables waking wakes.
// A typo in a key is a load error, not a silently ignored override.
func TestProfileSkills(t *testing.T) {
	base := `
default_profile = "work"
default_route = "r"
[profiles.work]
agent = ["claude"]
[profiles.home]
agent = ["claude"]
[routes]
r = [
  {stage = "Dev", handler = "agent", skill = "tq-dev"},
  {stage = "Review", handler = "watch", until = "prs_merged", on_comments = "tq-pr", on_ci = "tq-ci", wake = "Dev"},
  {stage = "Done", handler = "terminal"},
]
bare = [
  {stage = "Dev", handler = "agent"},
  {stage = "Review", handler = "watch", until = "prs_merged"},
  {stage = "Done", handler = "terminal"},
]
wake = [
  {stage = "Dev", handler = "agent"},
  {stage = "Review", handler = "watch", until = "prs_merged", wake = "Dev"},
  {stage = "Done", handler = "terminal"},
]
`
	cfg, err := Load(write(t, base+"[profiles.work.skills]\nDev = \"team-dev\"\non_comments = \"team-pr\"\non_ci = \"team-ci\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	r, bare, wake := cfg.Routes["r"], cfg.Routes["bare"], cfg.Routes["wake"]
	for _, c := range []struct{ name, got, want string }{
		{"stage in work", cfg.SkillFor("work", r[0]), "team-dev"},
		{"on_comments in work", cfg.OnCommentsFor("work", r[1]), "team-pr"},
		{"on_ci in work", cfg.OnCIFor("work", r[1]), "team-ci"},
		{"stage in home", cfg.SkillFor("home", r[0]), "tq/dev"},
		{"on_comments in home", cfg.OnCommentsFor("home", r[1]), "tq/pr"},
		{"on_ci in home", cfg.OnCIFor("home", r[1]), "tq/ci"},
		{"route does not wake on review", cfg.OnCommentsFor("work", bare[1]), ""},
		{"route does not wake on CI", cfg.OnCIFor("work", bare[1]), ""},
		{"wake alone: comments", cfg.OnCommentsFor("home", wake[1]), "tq/pr"},
		{"wake alone: CI", cfg.OnCIFor("home", wake[1]), "tq/ci"},
		{"wake alone, profile skill", cfg.OnCIFor("work", wake[1]), "team-ci"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, expected %q", c.name, c.got, c.want)
		}
	}
	if _, err := Load(write(t, base+"[profiles.work.skills]\non_cl = \"team-ci\"\n")); err == nil || !strings.Contains(err.Error(), `"on_cl"`) {
		t.Errorf("a typo in a key is an error naming the key: %v", err)
	}
}

// An adapter is a builtin name or a command; an unknown fact kind or non-strings fail the load.
func TestAdapters(t *testing.T) {
	cfg, err := Load(write(t, minimal+"[adapters]\nprs = \"gitlab\"\nreleases = [\"tq-x\", \"releases\", \"--env\", \"prod\"]\nimages = {name = \"reg\", host = \"r.example.com\"}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Adapters["prs"].Builtin != "gitlab" || strings.Join(cfg.Adapters["releases"].Cmd, " ") != "tq-x releases --env prod" {
		t.Errorf("adapters: %+v", cfg.Adapters)
	}
	if a := cfg.Adapters["images"]; a.Builtin != "reg" || a.Options["host"] != "r.example.com" || len(a.Options) != 1 {
		t.Errorf("adapter with options: %+v", a)
	}
	for name, body := range map[string]string{
		"fact kind":   "[adapters]\ndeploys = \"x\"\n",
		"not strings": "[adapters]\nprs = [1, 2]\n",
		"empty":       "[adapters]\nprs = []\n",
		"no name":     "[adapters]\nprs = {host = \"x\"}\n",
	} {
		if _, err := Load(write(t, minimal+body)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// A typo in a key fails the load naming the key; adapter options are not unknown keys.
func TestLoadRejectsUnknownKeys(t *testing.T) {
	for key, body := range map[string]string{
		"releses":            "[adapters]\nreleses = [\"x\"]\n",
		"routes.quick.stge":  "",
		"profiles.work.agnt": "",
		"edtor":              "edtor = \"zed\"\n",
	} {
		cfg := minimal + body
		switch key {
		case "routes.quick.stge":
			cfg = strings.Replace(minimal, `{stage = "Todo", handler = "human"}`, `{stage = "Todo", handler = "human", stge = "x"}`, 1)
		case "profiles.work.agnt":
			cfg = strings.Replace(minimal, `agent = ["claude"]`, `agent = ["claude"]`+"\nagnt = \"x\"", 1)
		}
		if _, err := Load(write(t, cfg)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: expected an error naming the key, got %v", key, err)
		}
	}
	if _, err := Load(write(t, minimal+"[adapters]\nprs = {name = \"gitlab\", host = \"git.example.com\"}\n")); err != nil {
		t.Errorf("adapter options are not unknown keys: %v", err)
	}
}
