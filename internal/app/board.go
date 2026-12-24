package app

import (
	"context"
	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
	"slices"
)

func (a *App) Show(ctx context.Context, taskRef string) (TaskView, error) {
	var out TaskView
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		out, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

func (a *App) Board(ctx context.Context, includeDone bool) (BoardView, error) {
	out := BoardView{
		GeneratedAt: a.store.Now(),
		Language:    i18n.Language(),
		Columns:     model.StageColumns(a.cfg.Routes, []string{a.cfg.DefaultRoute}),
		Routes:      a.cfg.Routes,
		Checks:      a.cfg.Checks,
		Profiles:    profileViews(a.cfg),
		LabelTitles: model.TranslatedLabelTitles(),
		// A pass runs every `every`, PRs every prs_every: silence over several passes means the watcher stopped.
		WatchStaleAfter: int(max(3*a.cfg.Watch.Every.Duration, 2*a.cfg.Watch.PRsEvery.Duration).Seconds()),
		Editor:          a.cfg.Editor,
		Tasks:           []TaskView{},
	}
	type waiting struct {
		task  int
		s     store.Subtask
		stage model.Stage
		runs  []string // tabs tq opened for the subtask: an agent in the task folder has no worktree
	}
	var idle, withAgents []waiting
	var sessions []store.Task // board tasks in order, to look up open sessions
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		tasks, err := tx.Tasks(includeDone)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			v, err := a.taskView(tx, t)
			if err != nil {
				return err
			}
			out.Tasks = append(out.Tasks, v)
			sessions = append(sessions, t)
			subs, err := tx.Subs(t.ID)
			if err != nil {
				return err
			}
			for i, s := range subs {
				st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
				runs, err := tx.SubRuns(s.ID)
				if err != nil {
					return err
				}
				var tabs []string
				for _, r := range runs {
					if r.Terminal != "" {
						tabs = append(tabs, r.Terminal)
					}
				}
				if len(v.Subtasks[i].Worktrees) > 0 || len(tabs) > 0 {
					withAgents = append(withAgents, waiting{task: len(out.Tasks) - 1, s: s, runs: tabs})
				}
				if s.Status == model.SubActive && s.Phase == model.PhaseReady && st.Handler == model.HandlerAgent && (s.Worktree != "" || st.InTaskDir()) {
					idle = append(idle, waiting{task: len(out.Tasks) - 1, s: s, stage: st})
				}
			}
		}
		return nil
	})
	if err != nil || a.Runtime == nil || a.Runtime.Exec == nil {
		sortTasks(out.Tasks)
		return out, err
	}
	for i, t := range sessions {
		out.Tasks[i].SessionTab = a.sessionTab(ctx, t)
	}
	// Live agent tabs in the subtask's worktrees and of its runs let the board offer "Close agent".
	if byDir, err := a.Runtime.Exec.Agents(ctx); err == nil {
		live := map[string]bool{}
		for _, terms := range byDir {
			for _, term := range terms {
				live[term] = true
			}
		}
		for _, w := range withAgents {
			v := &out.Tasks[w.task]
			if sv := subView(v, w.s.Suffix); sv != nil {
				sv.AgentTabs = nil
				for _, p := range sv.Worktrees {
					sv.AgentTabs = append(sv.AgentTabs, byDir[p]...)
				}
				for _, term := range w.runs {
					if live[term] && !slices.Contains(sv.AgentTabs, term) {
						sv.AgentTabs = append(sv.AgentTabs, term)
					}
				}
				// The subtask is closed but an agent or a worktree is left: easy to forget to clean up.
				if left := leftOver(*sv); sv.Status != model.SubActive && left != "" {
					sv.LeftOpen, v.AgentsLeftOpen = true, true
					sv.State = SubState{sv.State.Text + " · " + left, "stale"}
				}
			}
		}
	}
	for _, w := range idle {
		if prev, live := a.previousTab(ctx, w.s, w.stage, 0, w.s.Worktree); live {
			if sv := subView(&out.Tasks[w.task], w.s.Suffix); sv != nil {
				sv.SessionTab = prev.Terminal
			}
		}
	}
	sortTasks(out.Tasks)
	return out, nil
}

func (a *App) Log(ctx context.Context, taskRef string, limit int) ([]store.Event, error) {
	var out []store.Event
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		out, err = tx.Events(t.ID, limit)
		return err
	})
	return out, err
}

func profileViews(cfg config.Config) map[string]ProfileView {
	out := map[string]ProfileView{}
	for name := range cfg.Profiles {
		argv := cfg.AgentFor(name, model.Stage{})
		out[name] = ProfileView{Agent: argv, AgentName: agents.Name(argv)}
	}
	return out
}

func subView(v *TaskView, suffix string) *SubView {
	for i := range v.Subtasks {
		if v.Subtasks[i].Suffix == suffix {
			return &v.Subtasks[i]
		}
	}
	return nil
}

func leftOver(sv SubView) string {
	switch {
	case len(sv.AgentTabs) > 0:
		return i18n.T("agent not closed")
	case len(sv.Worktrees) > 0:
		return i18n.T("worktree not removed")
	}
	return ""
}
