package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeSkipsDanglingRefs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "default_profile = \"work\"\ndefault_route = \"quick\"\n\n[profiles.work]\nagent = [\"claude\"]\n\n[routes]\nquick = [{stage = \"Todo\", handler = \"human\"}, {stage = \"Done\", handler = \"terminal\"}]\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	added, hints, err := Upgrade(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(added, " "), "default_check") {
		t.Errorf("default_check without a service check would break the config: %v", added)
	}
	if !strings.Contains(strings.Join(hints, " "), "default_check") {
		t.Errorf("expected a hint about default_check: %v", hints)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("the config does not load after the additions: %v", err)
	}
}

func TestUpgradeAddsMissingKeepsMine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	old := `# my config
stale_after = "3d"   # I like it this way
default_profile = "work"
default_route = "feature"
default_check = "service"

[profiles.work]
agent = ["claude"]

[routes]
feature = [
  {stage = "Todo", handler = "human"},
  {stage = "Observation", handler = "agent", requires = "check"},
  {stage = "Done", handler = "terminal"},
]

[checks.service]
title = "mine"
by = "agent"
text = "my check"
`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	added, hints, err := Upgrade(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	text := string(got)
	for _, want := range []string{"agent_language", "[agents]"} {
		if !strings.Contains(strings.Join(added, " "), want) {
			t.Errorf("%s not added: %v", want, added)
		}
	}
	for _, keep := range []string{`stale_after = "3d"   # I like it this way`, "# my config", `text = "my check"`, `agent = ["claude"]`} {
		if !strings.Contains(text, keep) {
			t.Errorf("mine was overwritten: %q", keep)
		}
	}
	if strings.Count(text, "feature = [") != 1 || strings.Count(text, "[checks.service]") != 1 {
		t.Error("my routes and checks must not be rewritten")
	}
	_ = hints
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the config does not load after the additions: %v\n%s", err, text)
	}
	if cfg.AgentLanguage == "" || cfg.Watch.PRsEvery.Duration == 0 || cfg.StaleAfter.Duration.Hours() != 72 {
		t.Errorf("values: %+v", cfg)
	}
	if added, _, _ := Upgrade(path); len(added) != 0 {
		t.Errorf("nothing to add the second time: %v", added)
	}
}

func TestUpgradeAddsNewRoutesAndHintsChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `default_profile = "work"
default_route = "feature"

[profiles.work]
agent = ["claude"]

[routes]
feature = [
  {stage = "Todo", handler = "human"},
  {stage = "Dev", handler = "agent", skill = "tq-dev"},
  {stage = "Done", handler = "terminal"},
]
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	added, hints, err := Upgrade(path)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(added, " ")
	for _, want := range []string{"routes.research", "routes.quick", "routes.direct", "checks.manual"} {
		if !strings.Contains(joined, want) {
			t.Errorf("%s not added: %v", want, added)
		}
	}
	if !strings.Contains(strings.Join(hints, " "), "Self-review") {
		t.Errorf("expected a hint about new feature stages: %v", hints)
	}
	cfg, err := Load(path)
	if err != nil {
		raw, _ := os.ReadFile(path)
		t.Fatalf("the config does not load: %v\n%s", err, raw)
	}
	if len(cfg.Routes["feature"]) != 3 || len(cfg.Routes["research"]) == 0 {
		t.Errorf("my route stays, the new one is added: %v", cfg.Routes)
	}
}

// A config made from its own example (key example) is upgraded from it, not from the builtin one.
func TestUpgradeFromOwnExample(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "company.toml")
	if err := os.WriteFile(from, append(Example(), []byte("\n[routes.company-only]\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	company := strings.Replace(string(Example()), "[routes]", "[routes]\ncompany = [{stage = \"Todo\", handler = \"human\"}, {stage = \"Done\", handler = \"terminal\"}]", 1)
	if err := os.WriteFile(from, []byte(company), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if created, err := Init(path, false, from); err != nil || !created {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	trimmed := strings.Replace(string(raw), "company = [{stage = \"Todo\", handler = \"human\"}, {stage = \"Done\", handler = \"terminal\"}]\n", "", 1)
	os.WriteFile(path, []byte(trimmed), 0o644)
	added, _, err := Upgrade(path)
	if err != nil || !strings.Contains(strings.Join(added, " "), "routes.company") {
		t.Fatalf("the route from my own example was not added: %v %v", added, err)
	}
}
