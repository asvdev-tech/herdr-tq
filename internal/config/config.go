package config

import (
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
)

//go:embed example.toml
var example []byte

// Example is the starter config `tq init` writes; the person edits it from there.
func Example() []byte { return example }

var ErrNoConfig = errors.New("no config")

type Duration struct{ time.Duration }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := parseDuration(string(b))
	d.Duration = v
	return err
}

// parseDuration also accepts days ("5d"), which time.ParseDuration does not.
func parseDuration(s string) (time.Duration, error) {
	var n int
	if _, err := fmt.Sscanf(s, "%dd", &n); err == nil && fmt.Sprintf("%dd", n) == s {
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

type Profile struct {
	Agent        model.AgentRef            `toml:"agent"`
	Agents       map[string]model.AgentRef `toml:"agents"` // stage → agent instead of the profile agent
	DefaultCheck string                    `toml:"default_check"`
	Skills       map[string]string         `toml:"skills"`       // stage, on_comments or on_ci → the team's own skill
	SkillAddons  map[string][]string       `toml:"skill_addons"` // on top of the shared [skill_addons]
	// RemoteControl makes Claude sessions in tabs visible in the Claude app (phone): --remote-control.
	RemoteControl bool `toml:"remote_control"`
	// Ticket transitions when I start and close a task (names from the tracker workflow); empty — leave it alone.
	TicketOnStart    string `toml:"ticket_on_start"`
	TicketOnClose    string `toml:"ticket_on_close"`
	TicketResolution string `toml:"ticket_resolution"`
	// SessionDirs are extra dirs the task session sees (--add-dir), e.g. ~/GoProjects; tq marks them trusted in Claude.
	SessionDirs []string `toml:"session_dirs"`
	// TicketURL links a task's ticket on the board; {key} is the ticket key: https://jira.example.com/browse/{key}.
	TicketURL string `toml:"ticket_url"`
}

// Check is what to verify after a release. By "me" means no agent: the watcher just asks me to check.
const (
	CheckByAgent = "agent"
	CheckByMe    = "me"
)

type Check struct {
	Title string `toml:"title" json:"title"`
	Text  string `toml:"text" json:"text"`
	By    string `toml:"by" json:"by"`
}

// Watch: a pass every Every (releases on each pass), PRs and comments every PRsEvery.
type Watch struct {
	Every    Duration `toml:"every"`
	PRsEvery Duration `toml:"prs_every"`
	// ReleaseTimeout: remind that there is no release this long after the merge; 0 — never.
	ReleaseTimeout Duration `toml:"release_timeout"`
	// PassTimeout bounds a pass so a hung call does not hold the watcher lock forever.
	PassTimeout Duration `toml:"pass_timeout"`
}

// Pipeline: tq pipeline starts no more agents while MaxAgents of them run on the whole board.
type Pipeline struct {
	MaxAgents int `toml:"max_agents"`
}

// Adapter is a fact source for the watcher: a builtin name or an external command (skills/tq/references/adapters.md).
type Adapter struct {
	Builtin string
	Options map[string]string // builtin options: prs = {name = "gitlab", host = "…"}
	Cmd     []string
}

func (a *Adapter) UnmarshalTOML(v any) error {
	switch x := v.(type) {
	case string:
		a.Builtin = x
	case map[string]any:
		for k, val := range x {
			str, ok := val.(string)
			if !ok {
				return i18n.Errorf("adapter option %s must be a string, not %v", k, val)
			}
			if k == "name" {
				a.Builtin = str
				continue
			}
			if a.Options == nil {
				a.Options = map[string]string{}
			}
			a.Options[k] = str
		}
		if a.Builtin == "" {
			return errors.New(i18n.T("an adapter with options needs name — the builtin's name"))
		}
	case []any:
		for _, arg := range x {
			s, ok := arg.(string)
			if !ok {
				return i18n.Errorf("adapter command must be a list of strings, not %v", arg)
			}
			a.Cmd = append(a.Cmd, s)
		}
	default:
		return i18n.Errorf("adapter must be a builtin name, {name = …, options} or a command as a list of strings, not %v", v)
	}
	if a.Builtin == "" && len(a.Cmd) == 0 {
		return errors.New(i18n.T("empty adapter"))
	}
	return nil
}

const (
	AdapterPRs      = "prs"
	AdapterReleases = "releases"
	AdapterImages   = "images"
	AdapterNotices  = "notices" // what to show me that tq does not model: alerts, checks after a rollout
	AdapterTracker  = "tracker" // title, status, ticket transitions
	AdapterCILog    = "ci_log"  // summary of a failed CI build for the agent
	AdapterSignals  = "signals" // events for stages with until = "signal": approved, signed, answered
)

var adapterKinds = []string{AdapterPRs, AdapterReleases, AdapterImages, AdapterNotices, AdapterTracker, AdapterCILog, AdapterSignals}

type Config struct {
	Watch    Watch    `toml:"watch"`
	Pipeline Pipeline `toml:"pipeline"`
	// CheckUpdates: the watcher asks GitHub once a day for a new tq release; unset means yes.
	CheckUpdates *bool              `toml:"check_updates"`
	Adapters     map[string]Adapter `toml:"adapters"`
	// Example is the config example tq setup takes new settings from; empty — the builtin one.
	Example    string   `toml:"example"`
	StaleAfter Duration `toml:"stale_after"`
	// ArchiveAfter: a task closed this long ago leaves the board for the archive; zero — never.
	ArchiveAfter   Duration               `toml:"archive_after"`
	DefaultProfile string                 `toml:"default_profile"`
	DefaultRoute   string                 `toml:"default_route"`
	DefaultCheck   string                 `toml:"default_check"`
	Profiles       map[string]Profile     `toml:"profiles"`
	Routes         map[string]model.Route `toml:"routes"`
	Checks         map[string]Check       `toml:"checks"`
	// WorktreesDir defaults to where Herdr app keeps its worktrees.
	WorktreesDir string `toml:"worktrees_dir"`
	// TasksDir holds task folders: the task session starts there and artifacts go there.
	TasksDir string `toml:"tasks_dir"`
	// Agents by name: profiles and stages refer to them, so the launch command lives in one place.
	Agents map[string][]string `toml:"agents"`
	// AgentLanguage is the language agents write answers, PRs and reports in; empty — unspecified.
	AgentLanguage string `toml:"agent_language"`
	// Language — language of tq's own messages, board and agent briefs: "en" (default) or "ru".
	Language string `toml:"language"`
	// SkillAddons: skill → addon skills; where they disagree with the skill, the addons win.
	SkillAddons map[string][]string `toml:"skill_addons"`
	// Editor is a name from Editors: the IDE tq open uses for worktrees and files.
	Editor  string            `toml:"editor"`
	Editors map[string]Editor `toml:"editors"`
}

// Editor commands take {dir}, {file}, {line}. With App (bundle id) the first argument is a path inside
// the app bundle on macOS, so no wrapper in PATH is needed; elsewhere Command from PATH replaces it.
type Editor struct {
	App     string   `toml:"app"`
	Command string   `toml:"command"`
	Dir     []string `toml:"dir"`
	File    []string `toml:"file"`
}

// EditorPresets can be chosen by name; [editors] in the config adds to and overrides them.
var EditorPresets = map[string]Editor{
	"openidea": {App: "ai.l0ng.openidea", Command: "openidea", Dir: []string{"Contents/Resources/bin/openidea", "{dir}"},
		File: []string{"Contents/Resources/bin/openidea", "{dir}", "{file}:{line}"}},
	"zed": {App: "dev.zed.Zed", Command: "zed", Dir: []string{"Contents/MacOS/cli", "{dir}"},
		File: []string{"Contents/MacOS/cli", "{dir}", "{file}:{line}"}},
	"goland": jetbrains("com.jetbrains.goland", "goland"),
	"idea":   jetbrains("com.jetbrains.intellij", "idea"),
	"code": {App: "com.microsoft.VSCode", Command: "code", Dir: []string{"Contents/Resources/app/bin/code", "{dir}"},
		File: []string{"Contents/Resources/app/bin/code", "{dir}", "-g", "{file}:{line}"}},
}

func jetbrains(app, bin string) Editor {
	exe := "Contents/MacOS/" + bin
	return Editor{App: app, Command: bin, Dir: []string{exe, "{dir}"}, File: []string{exe, "{dir}", "--line", "{line}", "{file}"}}
}

func Load(path string) (Config, error) {
	cfg := Config{
		Watch: Watch{Every: Duration{time.Minute}, PRsEvery: Duration{5 * time.Minute},
			ReleaseTimeout: Duration{4 * time.Hour}, PassTimeout: Duration{10 * time.Minute}},
		Pipeline:     Pipeline{MaxAgents: 3},
		StaleAfter:   Duration{5 * 24 * time.Hour},
		ArchiveAfter: Duration{14 * 24 * time.Hour},
		WorktreesDir: "~/.herdr/worktrees",
		TasksDir:     "~/.herdr/tq",
	}
	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return cfg, i18n.Errorf("%w %s: create it with `tq init`", ErrNoConfig, path)
		}
		return cfg, i18n.Errorf("config %s: %w", path, err)
	}
	// An unknown key would silently do nothing: a typo in an adapter or stage name would look like a setting.
	if keys := md.Undecoded(); len(keys) > 0 {
		names := make([]string, len(keys))
		for i, k := range keys {
			names[i] = k.String()
		}
		return cfg, i18n.Errorf("config %s: unknown keys %s — a typo or a setting this tq version does not have", path, strings.Join(names, ", "))
	}
	for name, e := range EditorPresets {
		if _, ok := cfg.Editors[name]; !ok {
			if cfg.Editors == nil {
				cfg.Editors = map[string]Editor{}
			}
			cfg.Editors[name] = e
		}
	}
	cfg.renameOldSkills()
	if err := cfg.Validate(); err != nil {
		return cfg, i18n.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if len(c.Routes) == 0 {
		return errors.New(i18n.T("no routes in [routes]"))
	}
	for kind := range c.Adapters {
		if !slices.Contains(adapterKinds, kind) {
			return i18n.Errorf("adapters.%s: no such adapter kind — %s", kind, strings.Join(adapterKinds, ", "))
		}
	}
	for name, r := range c.Routes {
		if err := r.Validate(name); err != nil {
			return err
		}
	}
	if _, ok := c.Routes[c.DefaultRoute]; !ok {
		return i18n.Errorf("default_route %q: no such route", c.DefaultRoute)
	}
	if _, ok := c.Profiles[c.DefaultProfile]; !ok {
		return i18n.Errorf("default_profile %q: no such profile", c.DefaultProfile)
	}
	if err := c.validateAgents(); err != nil {
		return err
	}
	if c.ArchiveAfter.Duration < 0 {
		return i18n.Errorf("archive_after %s: cannot be negative", c.ArchiveAfter.Duration)
	}
	if c.Pipeline.MaxAgents < 1 {
		return i18n.Errorf("pipeline.max_agents %d: at least 1", c.Pipeline.MaxAgents)
	}
	for name, e := range c.Editors {
		if len(e.Dir) == 0 || len(e.File) == 0 {
			return i18n.Errorf("editors.%s: both commands are needed, dir and file", name)
		}
	}
	if _, ok := c.Editors[c.Editor]; c.Editor != "" && !ok {
		return i18n.Errorf("editor %q: no such IDE among the presets or in [editors]", c.Editor)
	}
	for name, ch := range c.Checks {
		if ch.By != CheckByAgent && ch.By != CheckByMe {
			return i18n.Errorf("checks.%s.by %q: expected agent or me", name, ch.By)
		}
	}
	checkRef := func(where, name string) error {
		if _, ok := c.Checks[name]; name != "" && !ok {
			return i18n.Errorf("%s %q: no such check in [checks]", where, name)
		}
		return nil
	}
	if err := checkRef("default_check", c.DefaultCheck); err != nil {
		return err
	}
	for name, p := range c.Profiles {
		if err := checkRef("profiles."+name+".default_check", p.DefaultCheck); err != nil {
			return err
		}
	}
	return nil
}

// SkillFor: the profile override, otherwise the stage skill from the route.
// oldSkills — skills tq shipped before they became sections of the single `tq` skill.
var oldSkills = map[string]string{
	"tq-ci": "tq/ci", "tq-dev": "tq/dev", "tq-observe": "tq/observe", "tq-open-pr": "tq/open-pr",
	"tq-plan": "tq/plan", "tq-pr": "tq/pr", "tq-push": "tq/push", "tq-research": "tq/research",
	"tq-review": "tq/review", "tq-test": "tq/test", "tq-setup": "tq/setup",
}

// OldSkills — names of skills tq no longer ships; tq setup removes their installed copies.
func OldSkills() []string { return slices.Sorted(maps.Keys(oldSkills)) }

// renameOldSkills keeps configs written before the merge working: stage skills and addon keys move to sections.
func (c *Config) renameOldSkills() {
	re := func(s string) string {
		if n, ok := oldSkills[s]; ok {
			return n
		}
		return s
	}
	for name, r := range c.Routes {
		for i := range r {
			r[i].Skill, r[i].OnComments, r[i].OnCI = re(r[i].Skill), re(r[i].OnComments), re(r[i].OnCI)
		}
		c.Routes[name] = r
	}
	rekey := func(m map[string][]string) map[string][]string {
		out := make(map[string][]string, len(m))
		for k, v := range m {
			out[re(k)] = append(out[re(k)], v...)
		}
		return out
	}
	c.SkillAddons = rekey(c.SkillAddons)
	for name, p := range c.Profiles {
		for k, v := range p.Skills {
			p.Skills[k] = re(v)
		}
		p.SkillAddons = rekey(p.SkillAddons)
		c.Profiles[name] = p
	}
}

func (c Config) UpdateChecks() bool { return c.CheckUpdates == nil || *c.CheckUpdates }

func (c Config) SkillFor(profile string, st model.Stage) string {
	if s := c.Profiles[profile].Skills[st.Name]; s != "" {
		return s
	}
	return st.Skill
}

// [profiles.*.skills] keys for wake-up skills: the route turns waking on, a profile only swaps the skill.
const (
	SkillOnComments = "on_comments"
	SkillOnCI       = "on_ci"
)

// OnCommentsFor is the skill for review comments, requested changes and conflicts; empty — the stage does not wake.
func (c Config) OnCommentsFor(profile string, st model.Stage) string {
	return c.wakeSkill(profile, SkillOnComments, st, cmp.Or(st.OnComments, "tq/pr"))
}

// OnCIFor is the skill for failed builds and releases; empty — the stage does not wake.
func (c Config) OnCIFor(profile string, st model.Stage) string {
	return c.wakeSkill(profile, SkillOnCI, st, cmp.Or(st.OnCI, "tq/ci"))
}

func (c Config) wakeSkill(profile, key string, st model.Stage, route string) string {
	if st.Wake == "" {
		return ""
	}
	return cmp.Or(c.Profiles[profile].Skills[key], route)
}

// AgentFor: the profile's agent for this stage, else the route stage's agent, else the profile agent.
func (c Config) AgentFor(profile string, st model.Stage) []string {
	return c.resolve(c.agentRef(profile, st))
}

func (c Config) agentRef(profile string, st model.Stage) model.AgentRef {
	p := c.Profiles[profile]
	if ref, ok := p.Agents[st.Name]; ok && !ref.IsZero() {
		return ref
	}
	if !st.Agent.IsZero() {
		return st.Agent
	}
	return p.Agent
}

func (c Config) resolve(ref model.AgentRef) []string {
	if ref.Name != "" {
		return c.Agents[ref.Name]
	}
	return ref.Argv
}

// validateAgents: agent names exist, and a stage with continue runs the same agent whose session it continues.
func (c Config) validateAgents() error {
	check := func(where string, ref model.AgentRef) error {
		if _, ok := c.Agents[ref.Name]; ref.Name != "" && !ok {
			return i18n.Errorf("%s: agent %q is not in [agents]", where, ref.Name)
		}
		return nil
	}
	stages := map[string]bool{}
	for rname, r := range c.Routes {
		for _, st := range r {
			stages[st.Name] = true
			if err := check(i18n.T("routes.%s, stage %s", rname, st.Name), st.Agent); err != nil {
				return err
			}
		}
	}
	for pname, p := range c.Profiles {
		if err := check("profiles."+pname+".agent", p.Agent); err != nil {
			return err
		}
		for key := range p.Skills {
			if !stages[key] && key != SkillOnComments && key != SkillOnCI {
				return i18n.Errorf("profiles.%s.skills: %q is not a route stage, on_comments or on_ci", pname, key)
			}
		}
		for stage, ref := range p.Agents {
			if !stages[stage] {
				return i18n.Errorf("profiles.%s.agents: stage %q is in no route", pname, stage)
			}
			if err := check(fmt.Sprintf("profiles.%s.agents.%s", pname, stage), ref); err != nil {
				return err
			}
		}
		for rname, r := range c.Routes {
			for _, st := range r {
				prev, ok := r.Stage(st.Continue)
				if st.Continue == "" || !ok {
					continue
				}
				a, b := c.AgentFor(pname, st), c.AgentFor(pname, prev)
				if !slices.Equal(a, b) {
					return i18n.Errorf("profile %s, route %s: stage %s continues the session of %s, but their agents differ (%s and %s) — another agent's session cannot be continued: give them one agent or remove continue from %s",
						pname, rname, st.Name, prev.Name, strings.Join(a, " "), strings.Join(b, " "), st.Name)
				}
			}
		}
	}
	return nil
}

func Expand(path string) string {
	if len(path) > 1 && path[:2] == "~/" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// SkillAddonsFor: shared addons, then the profile's, without repeats.
func (c Config) SkillAddonsFor(profile, skill string) []string {
	var out []string
	for _, name := range append(slices.Clone(c.SkillAddons[skill]), c.Profiles[profile].SkillAddons[skill]...) {
		if name != "" && name != skill && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func (c Config) DefaultCheckFor(profile string) string {
	if p := c.Profiles[profile].DefaultCheck; p != "" {
		return p
	}
	return c.DefaultCheck
}

type Paths struct {
	Config string
	Data   string
}

func (p Paths) DB() string      { return filepath.Join(p.Data, "tq.db") }
func (p Paths) Changed() string { return filepath.Join(p.Data, "changed") }

// DefaultPaths: TQ_CONFIG and TQ_HOME override the locations (tests, a second registry).
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	p := Paths{
		Config: filepath.Join(home, ".config", "tq", "config.toml"),
		Data:   filepath.Join(home, ".local", "share", "tq"),
	}
	if v := os.Getenv("TQ_CONFIG"); v != "" {
		p.Config = v
	}
	if v := os.Getenv("TQ_HOME"); v != "" {
		p.Data = v
	}
	return p, nil
}

// Init does not touch an existing config without force. A custom example (from) is recorded under the
// example key, so tq setup later takes new settings from it too.
func Init(path string, force bool, from string) (bool, error) {
	if _, err := os.Stat(path); err == nil && !force {
		return false, nil
	}
	body, err := ExampleAt(from)
	if err != nil {
		return false, err
	}
	if from != "" && !exampleKeyRe.Match(body) {
		body = append([]byte(fmt.Sprintf("# The example tq setup takes new settings from.\nexample = %q\n\n", from)), body...)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, body, 0o644)
}

var exampleKeyRe = regexp.MustCompile(`(?m)^example\s*=`)

// ExampleAt reads a config example from a file; empty — the builtin one.
func ExampleAt(path string) ([]byte, error) {
	if path == "" {
		return example, nil
	}
	b, err := os.ReadFile(Expand(path))
	if err != nil {
		return nil, i18n.Errorf("config example: %w", err)
	}
	return b, nil
}

// RegistryEnv passes TQ_HOME and TQ_CONFIG on so a child tq writes to the same registry.
func RegistryEnv() []string {
	var env []string
	for _, k := range []string{"TQ_HOME", "TQ_CONFIG"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}
