package app

import (
	"context"
	"errors"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
	"os"
	"slices"
)

// Stopped is what "Close agent" did.
type Stopped struct {
	Tabs      int      `json:"tabs"`
	Worktrees []string `json:"worktrees_removed,omitempty"` // removed worktrees of a closed subtask
}

func (a *App) StopAgents(ctx context.Context, taskRef, suffix string) (Stopped, error) {
	var out Stopped
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return out, errNoRuntime
	}
	var t store.Task
	var s store.Subtask
	var runs []store.Run
	var ws []store.Worktree
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		if t, s, err = a.taskSub(tx, taskRef, suffix); err != nil {
			return err
		}
		extra, err := tx.TaskWorktrees(t.ID)
		if err != nil {
			return err
		}
		ws = trees(s, extra[s.ID])
		runs, err = tx.SubRuns(s.ID)
		return err
	})
	if err != nil {
		return out, err
	}
	// A closed subtask no longer needs its worktrees. If something is unsaved there, the agent stays open:
	// it is the easiest one to ask what that is.
	var remove []store.Worktree
	if s.Status != model.SubActive {
		for _, w := range ws {
			// A folder deleted by hand is as good as removed; otherwise its record makes the pipeline close it again.
			if !dirExists(w.Path) {
				remove = append(remove, w)
				continue
			}
			left, err := a.git().Unsaved(ctx, w.Path)
			if err != nil {
				return out, err
			}
			if left != "" {
				return out, usage("in worktree %s: %s — ask the agent in its tab, it is not closed", w.Path, left)
			}
			remove = append(remove, w)
		}
	}
	// Close both run tabs and agents opened by hand in the worktrees: tq does not know about the latter.
	var terms []string
	for _, r := range runs {
		if r.Terminal != "" && a.terminalLive(ctx, r.Terminal) {
			terms = append(terms, r.Terminal)
		}
	}
	if byDir, err := a.Runtime.Exec.Agents(ctx); err == nil {
		for _, w := range ws {
			terms = append(terms, byDir[w.Path]...)
		}
	}
	slices.Sort(terms)
	terms = slices.Compact(terms)
	for _, term := range terms {
		if err := a.Runtime.Exec.Close(ctx, term); err != nil {
			return out, i18n.Errorf("tab %s: %w", term, err)
		}
		out.Tabs++
	}
	for _, w := range remove {
		if err := a.git().RemoveWorktree(ctx, w.Repo, w.Path); err != nil {
			return out, i18n.Errorf("remove worktree: %w", err)
		}
		out.Worktrees = append(out.Worktrees, w.Path)
	}
	return out, a.store.Write(ctx, func(tx *store.Tx) error {
		r, err := tx.ActiveRun(s.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil {
			if err := tx.FinishRun(r.ID, model.RunCancelled, model.OutcomeStopped, i18n.T("I closed the agent")); err != nil {
				return err
			}
			if s.Phase == model.PhaseRunning {
				if err := tx.SetSubPhase(s.ID, model.PhaseReady); err != nil {
					return err
				}
			}
		}
		if _, err := tx.CloseRequests(t.ID, &s.ID, model.ReqAgentBlocked); err != nil {
			return err
		}
		if err := tx.SetSubSpace(s.ID, ""); err != nil {
			return err
		}
		if len(remove) > 0 {
			if err := tx.UpdateSubWorkspace(s.ID, s.Branch, "", s.Phase); err != nil {
				return err
			}
			if err := tx.DeleteSubWorktrees(s.ID); err != nil {
				return err
			}
		}
		return tx.AddEvent(t.ID, &s.ID, a.Actor, "agent.closed", payload(map[string]any{"tabs": out.Tabs, "worktrees_removed": out.Worktrees}))
	})
}

// oneOff: nobody continues or wakes this agent's session (e.g. a reviewer).
func (a *App) oneOff(route string, st model.Stage) bool {
	// A watcher stage (Review) runs the author's woken session, which is not one-off.
	if st.Handler != model.HandlerAgent || st.Background || st.Continue != "" {
		return false
	}
	r := a.cfg.Routes[route]
	// I accept the agent's result and may have questions, so the session must stay alive.
	if next, ok := r.Next(st.Name, nil); ok && next.Handler == model.HandlerHuman {
		return false
	}
	for _, other := range r {
		if other.Continue == st.Name || other.Wake == st.Name || other.OnChanges == st.Name {
			return false
		}
	}
	return true
}

// closeOneOff closes a one-off agent's tab after its report; on fail and degraded it stays to show what went wrong.
func (a *App) closeOneOff(ctx context.Context, route string, run store.Run) {
	st, _ := a.cfg.Routes[route].Stage(run.Stage)
	if run.Terminal == "" || run.Mode != model.RunTab || run.Outcome == model.Fail || run.Outcome == model.Degraded || !a.oneOff(route, st) {
		return
	}
	a.Runtime.Exec.Close(ctx, run.Terminal)
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
