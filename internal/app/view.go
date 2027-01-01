package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// Views are the `tq … --json` contract with the Herdr app mod: fields are only ever added.

type DepView struct {
	On        string `json:"on"`
	Until     string `json:"until"`
	Satisfied bool   `json:"satisfied"`
	Auto      bool   `json:"auto,omitempty"` // the final subtask waits for it without after
}

type SubView struct {
	Final  bool   `json:"final,omitempty"` // waits for all the others and sums the task up
	Suffix string `json:"suffix"`
	Order  int    `json:"order"` // position in the execution order: 1, 2, 3…
	Title  string `json:"title"`
	Space  string `json:"space,omitempty"` // Herdr app workspace holding the agent tabs
	// SessionTab is an open agent session of the current stage that tq does not track (no run was started).
	SessionTab     string              `json:"session_tab,omitempty"`
	AgentTabs      []string            `json:"agent_tabs,omitempty"` // live agent tabs in the subtask worktrees and of its runs
	LeftOpen       bool                `json:"left_open,omitempty"`  // closed, but agent tabs are still open
	Worktrees      []string            `json:"worktrees,omitempty"`  // subtask worktrees, the main one first
	Route          string              `json:"route"`
	Stage          string              `json:"stage"`
	Handler        model.Handler       `json:"handler"`
	Until          string              `json:"until,omitempty"`
	Signal         string              `json:"signal,omitempty"`    // the event a stage with until = "signal" waits for
	WithCode       bool                `json:"with_code,omitempty"` // the route works with code: PRs, a repository
	Background     bool                `json:"background,omitempty"`
	StartAfter     string              `json:"start_after,omitempty"`
	Phase          model.Phase         `json:"phase"`
	Status         model.SubStatus     `json:"status"`
	StageEnteredAt time.Time           `json:"stage_entered_at"`
	Skipped        []string            `json:"skipped"`
	Repo           string              `json:"repo,omitempty"`
	Branch         string              `json:"branch,omitempty"`
	Deps           []DepView           `json:"deps"`
	StartBlocked   bool                `json:"start_blocked"`
	PRs            []store.PR          `json:"prs"`
	NeedsMe        bool                `json:"needs_me"`
	Asks           []model.RequestKind `json:"asks"`           // kinds of open requests to me on the subtask
	Tone           model.Tone          `json:"tone,omitempty"` // the worst tone of those requests
	CheckText      string              `json:"check_text"`
	Note           string              `json:"note,omitempty"`
	CheckTemplate  string              `json:"check_template,omitempty"`
	Run            *RunView            `json:"run,omitempty"`
	State          SubState            `json:"state"`
	Next           string              `json:"next,omitempty"` // next route stage, skips considered
}

// RunView is the subtask's last agent run: the board shows whether it is working and opens its tab.
type RunView struct {
	ID       int64           `json:"id"`
	Stage    string          `json:"stage"`
	Mode     model.RunMode   `json:"mode"`
	Terminal string          `json:"terminal"`
	Status   model.RunStatus `json:"status"`
}

type CheckView struct {
	N          int    `json:"n"`
	Text       string `json:"text"`
	Done       bool   `json:"done"`
	PromotedTo string `json:"promoted_to,omitempty"`
}

type TaskView struct {
	Pipeline       *PipelineView    `json:"pipeline,omitempty"`         // nil — the pipeline is off
	AgentsLeftOpen bool             `json:"agents_left_open,omitempty"` // a closed subtask still has an agent open
	SessionTab     string           `json:"session_tab,omitempty"`      // open tab of the task session
	StatusTitle    string           `json:"status_title"`
	Key            string           `json:"key"`
	LocalKey       string           `json:"local_key"`
	Ticket         string           `json:"ticket,omitempty"`
	TicketStatus   string           `json:"ticket_status,omitempty"`
	TicketURL      string           `json:"ticket_url,omitempty"`
	Dir            string           `json:"dir,omitempty"` // task folder, if created
	Title          string           `json:"title"`
	Profile        string           `json:"profile"`
	Status         model.TaskStatus `json:"status"`
	PausedUntil    *time.Time       `json:"paused_until,omitempty"`
	PauseReason    string           `json:"pause_reason,omitempty"`
	LastActivity   time.Time        `json:"last_activity"`
	Labels         model.Labels     `json:"labels"`
	Tone           model.Tone       `json:"tone,omitempty"` // the worst tone of open requests to me
	Subtasks       []SubView        `json:"subtasks"`
	Checklist      []CheckView      `json:"checklist"`
	Requests       []store.Request  `json:"requests"`
	LoosePRs       []store.PR       `json:"loose_prs"`
}

type BoardView struct {
	GeneratedAt time.Time               `json:"generated_at"`
	Language    string                  `json:"language"` // board labels follow tq's language
	Columns     []string                `json:"columns"`
	Routes      map[string]model.Route  `json:"routes"`
	Checks      map[string]config.Check `json:"checks"`
	Profiles    map[string]ProfileView  `json:"profiles"`
	Watch       json.RawMessage         `json:"watch,omitempty"` // result of the last watcher pass, if any
	LabelTitles map[string]string       `json:"label_titles"`
	// WatchStaleAfter: seconds without a watcher pass before it is considered stuck.
	WatchStaleAfter int        `json:"watch_stale_after"`
	DataDir         string     `json:"data_dir"`                // tq data directory; the board watches it for changes
	Editor          string     `json:"editor,omitempty"`        // IDE for tq open; empty if not chosen
	Update          string     `json:"update,omitempty"`        // a newer tq release to offer
	Archived        int        `json:"archived,omitempty"`      // closed tasks in the archive, not on the board
	ArchiveAfter    int        `json:"archive_after,omitempty"` // seconds; zero — closed tasks stay on the board
	Tasks           []TaskView `json:"tasks"`
}

func (a *App) taskView(tx *store.Tx, t store.Task) (TaskView, error) {
	subs, err := tx.Subs(t.ID)
	if err != nil {
		return TaskView{}, err
	}
	checks, err := tx.Checklist(t.ID)
	if err != nil {
		return TaskView{}, err
	}
	requests, err := tx.OpenRequests(t.ID)
	if err != nil {
		return TaskView{}, err
	}
	allPRs, err := tx.PRs(t.ID)
	if err != nil {
		return TaskView{}, err
	}

	siblings := map[int64]store.Subtask{}
	for _, s := range subs {
		siblings[s.ID] = s
	}
	depRows, err := tx.TaskDeps(t.ID)
	if err != nil {
		return TaskView{}, err
	}
	extra, err := tx.TaskWorktrees(t.ID)
	if err != nil {
		return TaskView{}, err
	}
	latest, err := tx.LatestRuns(t.ID)
	if err != nil {
		return TaskView{}, err
	}
	v := TaskView{
		Key: t.Key(), LocalKey: t.LocalKey, StatusTitle: t.Status.Title(), Ticket: t.Ticket, Title: t.Title, Profile: t.Profile, Status: t.Status,
		PausedUntil: t.PausedUntil, PauseReason: t.PauseReason, LastActivity: t.LastActivity, TicketStatus: t.TicketStatus,
		Subtasks: []SubView{}, Checklist: []CheckView{}, Requests: requests, LoosePRs: []store.PR{},
	}
	if v.Requests == nil {
		v.Requests = []store.Request{}
	}
	switch pl, err := tx.PipelineOf(t.ID); {
	case err == nil && pl.On():
		v.Pipeline = &PipelineView{Until: pl.Until, MaxAgents: pl.MaxAgents, CloseDone: pl.CloseDone}
		for _, r := range latest {
			if r.Status == model.RunRunning {
				v.Pipeline.Running++
			}
		}
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return TaskView{}, err
	}
	if t.Dir != "" && dirExists(t.Dir) {
		v.Dir = t.Dir
	}
	if tpl := a.cfg.Profiles[t.Profile].TicketURL; tpl != "" && t.Ticket != "" {
		v.TicketURL = strings.ReplaceAll(tpl, "{key}", url.PathEscape(t.Ticket))
	}
	var prs []model.OpenPR
	for _, p := range allPRs {
		if p.Sub == "" {
			v.LoosePRs = append(v.LoosePRs, p)
		}
		if p.State == "open" {
			prs = append(prs, model.OpenPR{Repo: p.Repo, Number: p.Number, Sub: p.Sub})
		}
	}
	in := model.LabelInput{
		Task:         model.TaskState{Status: t.Status, PausedUntil: t.PausedUntil, LastActivity: t.LastActivity},
		OpenPRs:      prs,
		OpenRequests: len(requests),
	}
	for i, s := range subs {
		var mine []store.DepRow
		for _, d := range depRows {
			if d.SubID == s.ID {
				mine = append(mine, d)
			}
		}
		deps, err := a.depsFrom(tx, s, mine, siblings)
		if err != nil {
			return TaskView{}, err
		}
		sv := SubView{
			Final: s.Final, Suffix: s.Suffix, Order: i + 1, Title: s.Title, Space: s.Space, Worktrees: treePaths(trees(s, extra[s.ID])), Route: s.Route, Stage: s.Stage, Phase: s.Phase, Status: s.Status,
			StageEnteredAt: s.StageEnteredAt, Skipped: s.Skipped, Repo: s.Repo, Branch: s.Branch,
			Deps: []DepView{}, PRs: []store.PR{}, Asks: []model.RequestKind{}, CheckText: s.CheckText, CheckTemplate: s.CheckTemplate, Note: s.Note,
		}
		for _, p := range allPRs {
			if p.Sub == s.Suffix {
				sv.PRs = append(sv.PRs, p)
			}
		}
		if r, ok := latest[s.ID]; ok {
			sv.Run = &RunView{ID: r.ID, Stage: r.Stage, Mode: r.Mode, Terminal: r.Terminal, Status: r.Status}
		}
		for _, r := range requests {
			if r.Sub == s.Suffix {
				sv.NeedsMe = true
				sv.Asks = append(sv.Asks, r.Kind)
				sv.Tone = model.Worse(sv.Tone, r.Tone)
			}
		}
		if st, ok := a.cfg.Routes[s.Route].Stage(s.Stage); ok {
			sv.Handler, sv.Until, sv.Signal, sv.Background, sv.StartAfter = st.Handler, st.Until, st.Signal, st.Background, st.StartAfter
		}
		sv.WithCode = a.cfg.Routes[s.Route].NeedsRepo()
		for _, d := range deps {
			sv.Deps = append(sv.Deps, DepView{On: d.On, Until: d.Until, Satisfied: d.Satisfied(), Auto: d.Auto})
			if !d.Satisfied() && s.Status == model.SubActive && a.cfg.Routes[s.Route].Index(s.Stage) == 0 {
				sv.StartBlocked = true
			}
		}
		route := a.cfg.Routes[s.Route]
		sv.State = subState(sv, route)
		if next, ok := route.Next(s.Stage, s.Skipped); ok && s.Status == model.SubActive {
			sv.Next = next.Name
		}
		v.Subtasks = append(v.Subtasks, sv)
		in.Subs = append(in.Subs, model.SubSummary{Suffix: s.Suffix, Stage: s.Stage, Status: s.Status})
	}
	for _, c := range checks {
		v.Checklist = append(v.Checklist, CheckView{N: c.N, Text: c.Text, Done: c.Done, PromotedTo: c.PromotedTo})
		in.Checklist = append(in.Checklist, model.ChecklistItem{Text: c.Text, Done: c.Done, PromotedTo: c.PromotedTo})
	}
	v.Labels = model.ComputeLabels(in, a.store.Now(), a.cfg.StaleAfter.Duration)
	for _, r := range requests {
		v.Tone = model.Worse(v.Tone, r.Tone)
	}
	return v, nil
}

func (a *App) depsOf(tx *store.Tx, s store.Subtask, siblings map[int64]store.Subtask) ([]model.Dep, error) {
	rows, err := tx.Deps(s.ID)
	if err != nil {
		return nil, err
	}
	return a.depsFrom(tx, s, rows, siblings)
}

// depsFrom resolves s's dependencies with the state of the subtasks they point to, taken from siblings.
func (a *App) depsFrom(tx *store.Tx, s store.Subtask, rows []store.DepRow, siblings map[int64]store.Subtask) ([]model.Dep, error) {
	var err error
	deps := make([]model.Dep, 0, len(rows))
	for _, r := range rows {
		on, ok := siblings[r.DependsOn]
		if !ok {
			if on, err = tx.SubByID(r.DependsOn); err != nil {
				return nil, err
			}
		}
		deps = append(deps, model.Dep{On: on.Suffix, Until: r.Until, OnRoute: a.cfg.Routes[on.Route], OnStage: on.Stage, OnStatus: on.Status})
	}
	if s.Final {
		return a.finalDeps(tx, s, siblings, deps)
	}
	return deps, nil
}

// sortTasks: what needs me first, then closable, then stale, then by recency.
func sortTasks(ts []TaskView) {
	rank := func(v TaskView) int {
		switch {
		case v.Labels.NeedsMe:
			return 0
		case v.Labels.Closable:
			return 1
		case v.Labels.Stale:
			return 2
		}
		return 3
	}
	slices.SortStableFunc(ts, func(x, y TaskView) int {
		if c := cmp.Compare(rank(x), rank(y)); c != 0 {
			return c
		}
		return y.LastActivity.Compare(x.LastActivity)
	})
}

type ProfileView struct {
	Agent     []string `json:"agent"`
	AgentName string   `json:"agent_name"` // how to name the profile's agent in labels: Claude, Codex…
}

func (v TaskView) routeOf(suffix string) string {
	for _, s := range v.Subtasks {
		if s.Suffix == suffix {
			return s.Route
		}
	}
	return ""
}
