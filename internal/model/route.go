package model

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

type Handler string

const (
	HandlerHuman    Handler = "human"
	HandlerAgent    Handler = "agent"
	HandlerWatch    Handler = "watch"
	HandlerTerminal Handler = "terminal"
)

// RequiresCheck: the stage cannot be entered without a "what to check after the release" assignment.
const RequiresCheck = "check"

const (
	UntilPRsMerged      = "prs_merged"
	UntilReleaseStarted = "release_started"
	UntilImagePublished = "image_published"
	// UntilChartUpdated: the image of the merged commit is in the chart on the default branch; GitOps rolls it out.
	UntilChartUpdated = "chart_updated"
	// UntilArtifactPublished: the artifact storage has a release file built from the PR merge commit; users self-update.
	UntilArtifactPublished = "artifact_published"
	// UntilSignal: the event named by the stage's signal, from a signals adapter or tq signal.
	UntilSignal = "signal"
)

// signalRe: a signal name goes into adapter answers and the command line as is.
var signalRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

// Workdir of an agent stage: a worktree of the subtask's repository (the default) or the task folder.
const (
	WorkdirRepo = "repo"
	WorkdirTask = "task"
)

// StartAfterReleaseDeployed: the stage agent starts once the release is deployed.
const StartAfterReleaseDeployed = "release_deployed"

// Wait is what a watcher stage waits for. Texts are English catalog keys: Moved takes the version,
// Late how long we have waited past release_timeout; show them via Title, MovedText and LateText.
type Wait struct {
	Label, Moved, Late string
	Release            bool // the event is a rollout of merged code (a PR or a push stage): release sources look for it
}

func (w Wait) Title() string                { return i18n.T(w.Label) }
func (w Wait) MovedText(what string) string { return i18n.T(w.Moved, what) }
func (w Wait) LateText(ago string) string   { return i18n.T(w.Late, ago) }

// Waits lists every until value; a new one is added here, not in config parsing.
var Waits = map[string]Wait{
	UntilPRsMerged: {Label: "waiting for PR merge"},
	UntilReleaseStarted: {Label: "waiting for release", Moved: "release %s started", Release: true,
		Late: "code was merged %s ago, but the release never started — start the release"},
	UntilChartUpdated: {Label: "waiting for rollout", Moved: "chart with %s is on the default branch — it is rolling out", Release: true,
		Late: "code was merged %s ago, but the image with it never reached the chart — check the default branch build and the image bump PR"},
	UntilArtifactPublished: {Label: "waiting for build", Moved: "build %s is published — users will get it as an update", Release: true,
		Late: "code was merged %s ago, but there is still no build with it in the artifact storage — check the default branch build"},
	UntilImagePublished: {Label: "waiting for image publication", Moved: "image published: %s",
		Late: "code was merged %s ago, but the image never appeared in the registry — check the build"},
	UntilSignal: {Moved: "event: %s"}, // no Label: the board shows the signal name instead
}

type Stage struct {
	Name       string  `toml:"stage" json:"name"`
	Handler    Handler `toml:"handler" json:"handler"`
	Skill      string  `toml:"skill" json:"skill,omitempty"`
	Optional   bool    `toml:"optional" json:"optional,omitempty"`
	Until      string  `toml:"until" json:"until,omitempty"`
	OnComments string  `toml:"on_comments" json:"on_comments,omitempty"`
	// OnComments and OnCI replace the default wake-up skills (tq/pr, tq/ci); without Wake nobody is woken.
	OnCI string `toml:"on_ci" json:"on_ci,omitempty"`
	// Wake is whose session the watcher wakes on any failure at this stage: CI, release, review, conflict.
	Wake       string `toml:"wake" json:"wake,omitempty"`
	Title      string `toml:"title" json:"title,omitempty"`
	Background bool   `toml:"background" json:"background,omitempty"`
	Requires   string `toml:"requires" json:"requires,omitempty"`
	StartAfter string `toml:"start_after" json:"start_after,omitempty"`
	// Agent overrides the profile's agent for this stage; Prompt is a custom brief template.
	Agent  AgentRef `toml:"agent" json:"agent,omitzero"`
	Prompt string   `toml:"prompt" json:"prompt,omitempty"`
	// Continue resumes the session of that stage's agent (or its own previous one) instead of starting a new one.
	Continue string `toml:"continue" json:"continue,omitempty"`
	// OnChanges is where a "changes" outcome returns the subtask; MaxRounds caps such rounds before calling me.
	OnChanges string `toml:"on_changes" json:"on_changes,omitempty"`
	MaxRounds int    `toml:"max_rounds" json:"max_rounds,omitempty"`
	// Push: the stage agent pushes to the default branch without a PR; tq keeps the reported commit to find the release.
	Push    bool   `toml:"push" json:"push,omitempty"`
	Workdir string `toml:"workdir" json:"workdir,omitempty"`
	Signal  string `toml:"signal" json:"signal,omitempty"`
}

type Route []Stage

// Observes: a post-rollout observation stage whose agent starts on an event and reports pass/degraded.
func (s Stage) Observes() bool { return s.Background || s.StartAfter != "" }

// InTaskDir: the agent works in the task folder, not in a worktree.
func (s Stage) InTaskDir() bool { return s.Workdir == WorkdirTask }

// InWorktree: the agent works in a worktree of the subtask's repository — in a tab, not in the task folder.
func (s Stage) InWorktree() bool { return !s.Background && !s.InTaskDir() }

// NeedsRepo: the route works with code — an agent in a worktree, a push, or a watcher waiting for a PR,
// a release or an image; its subtasks cannot be without a repository.
func (r Route) NeedsRepo() bool {
	return slices.ContainsFunc(r, func(s Stage) bool {
		return (s.Handler == HandlerWatch && s.Until != UntilSignal) || s.Push || (s.Handler == HandlerAgent && s.InWorktree())
	})
}

func (r Route) Index(name string) int {
	return slices.IndexFunc(r, func(s Stage) bool { return s.Name == name })
}

func (r Route) Stage(name string) (Stage, bool) {
	i := r.Index(name)
	if i < 0 {
		return Stage{}, false
	}
	return r[i], true
}

func (r Route) First() Stage { return r[0] }

// Release is the until of the stage waiting for a rollout (release_started, chart_updated); empty if none.
func (r Route) Release() string {
	for _, s := range r {
		if Waits[s.Until].Release {
			return s.Until
		}
	}
	return ""
}

// Session is the stage whose agent session the stage name runs in, following continue and wake
// (Test continues Dev, Review wakes Dev, Dev continues Research → Research).
func (r Route) Session(name string) string {
	for range r {
		st, ok := r.Stage(name)
		switch {
		case !ok:
			return name
		case st.Continue != "":
			name = st.Continue
		case st.Handler == HandlerWatch && st.Wake != "":
			name = st.Wake
		default:
			return name
		}
	}
	return name
}

func (r Route) Requires(what string) bool {
	return slices.ContainsFunc(r, func(s Stage) bool { return s.Requires == what })
}

func (r Route) Next(current string, skipped []string) (Stage, bool) {
	for i := r.Index(current) + 1; i > 0 && i < len(r); i++ {
		if !slices.Contains(skipped, r[i].Name) {
			return r[i], true
		}
	}
	return Stage{}, false
}

func (r Route) Validate(name string) error {
	if len(r) < 2 {
		return i18n.Errorf("route %s: at least two stages required", name)
	}
	seen := map[string]bool{}
	for i, s := range r {
		if s.Name == "" {
			return i18n.Errorf("route %s: stage %d has no name", name, i+1)
		}
		if seen[s.Name] {
			return i18n.Errorf("route %s: stage %s is repeated", name, s.Name)
		}
		seen[s.Name] = true
		switch s.Handler {
		case HandlerHuman, HandlerAgent, HandlerWatch:
			if i == len(r)-1 {
				return i18n.Errorf("route %s: the last stage must be terminal", name)
			}
		case HandlerTerminal:
			if i != len(r)-1 {
				return i18n.Errorf("route %s: terminal is allowed only as the last stage", name)
			}
		default:
			return i18n.Errorf("route %s: stage %s has an unknown handler %q", name, s.Name, s.Handler)
		}
		if s.StartAfter != "" && (s.Handler != HandlerAgent || s.StartAfter != StartAfterReleaseDeployed) {
			return i18n.Errorf("route %s: stage %s has start_after = %q — only %q is allowed, and only on an agent stage", name, s.Name, s.StartAfter, StartAfterReleaseDeployed)
		}
		if _, known := Waits[s.Until]; (s.Handler == HandlerWatch) != (s.Until != "") || (s.Until != "" && !known) {
			return i18n.Errorf("route %s: stage %s has until = %q — a watcher stage needs one, and only from the list: %s", name, s.Name, s.Until, strings.Join(waitNames(), ", "))
		}
		if (s.Until == UntilSignal) != (s.Signal != "") || (s.Signal != "" && !signalRe.MatchString(s.Signal)) {
			return i18n.Errorf("route %s: stage %s — until = \"signal\" goes with signal = \"<name>\" (lowercase Latin letters, digits, . _ -), and signal only with it", name, s.Name)
		}
		if s.Push && s.Handler != HandlerAgent {
			return i18n.Errorf("route %s: push is allowed only on an agent stage (%s)", name, s.Name)
		}
		if (s.Continue != "" || s.OnChanges != "") && s.Handler != HandlerAgent {
			return i18n.Errorf("route %s: continue and on_changes are allowed only on an agent stage (%s)", name, s.Name)
		}
		switch {
		case s.Workdir != "" && s.Workdir != WorkdirRepo && s.Workdir != WorkdirTask:
			return i18n.Errorf("route %s: stage %s has workdir = %q — only %q or %q", name, s.Name, s.Workdir, WorkdirRepo, WorkdirTask)
		case s.Workdir != "" && (s.Handler != HandlerAgent || s.Background):
			return i18n.Errorf("route %s: workdir is allowed only on an agent stage in a tab (%s)", name, s.Name)
		case s.InTaskDir() && s.Push:
			return i18n.Errorf("route %s: stage %s pushes code, so it cannot work in the task folder", name, s.Name)
		}
		if s.Requires != "" && s.Requires != RequiresCheck {
			return i18n.Errorf("route %s: stage %s has an unknown requirement %q", name, s.Name, s.Requires)
		}
		if s.Optional && (i == 0 || i == len(r)-1) {
			return i18n.Errorf("route %s: the first and last stages cannot be optional", name)
		}
	}
	for _, s := range r {
		if s.OnCI != "" && s.Wake == "" {
			return i18n.Errorf("route %s: stage %s has on_ci without wake — nobody to wake", name, s.Name)
		}
		for _, ref := range []string{s.Continue, s.OnChanges, s.Wake} {
			if ref != "" && !seen[ref] {
				return i18n.Errorf("route %s: stage %s refers to an unknown stage %q", name, s.Name, ref)
			}
		}
		// The agent session lives in its folder: it cannot be resumed from another one.
		if c, _ := r.Stage(s.Continue); s.Continue != "" && c.InTaskDir() != s.InTaskDir() {
			return i18n.Errorf("route %s: stage %s continues %s, which works in another folder (workdir)", name, s.Name, s.Continue)
		}
	}
	return nil
}

// StageColumns is the shared board column order across routes. A new stage goes before the next
// already known stage of its route: Waiting from approval goes before Done.
func StageColumns(routes map[string]Route, order []string) []string {
	var cols []string
	add := func(r Route) {
		for i, s := range r {
			if slices.Contains(cols, s.Name) {
				continue
			}
			at := len(cols)
			for _, next := range r[i+1:] {
				if j := slices.Index(cols, next.Name); j >= 0 {
					at = j
					break
				}
			}
			cols = slices.Insert(cols, at, s.Name)
		}
	}
	for _, name := range order {
		if r, ok := routes[name]; ok {
			add(r)
		}
	}
	names := make([]string, 0, len(routes))
	for name := range routes {
		if !slices.Contains(order, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		add(routes[name])
	}
	return cols
}

func waitNames() []string {
	names := make([]string, 0, len(Waits))
	for k := range Waits {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
