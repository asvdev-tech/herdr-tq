package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

const (
	agentStartGrace = 3 * time.Minute
	agentQuietAfter = 2 * time.Minute
)

// WatchAgents is the agent part of a watcher pass: start observers whose rollout has come, and look after
// running agents that exited, got stuck or went quiet.
func (a *App) WatchAgents(ctx context.Context) []error {
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return nil
	}
	var errs []error
	pending, runs, err := a.agentWork(ctx)
	if err != nil {
		return []error{err}
	}
	for _, p := range pending {
		if _, err := a.StartAgent(ctx, p[0], p[1]); err != nil {
			errs = append(errs, i18n.Errorf("%s/%s: starting the agent: %w", p[0], p[1], err))
		}
	}
	errs = append(errs, a.pickUpSessions(ctx)...)
	now := a.store.Now()
	for _, r := range runs {
		var st agents.State
		if r.Terminal != "" {
			if st, err = a.Runtime.Exec.State(ctx, r.Terminal); err != nil {
				st = agents.State{} // the terminal is gone, same as an exited agent
			}
		}
		// A slow start may have bound the run to a terminal that failed while its session lives in another.
		if !st.Live && r.Session != "" {
			if h, ok := a.Runtime.Exec.FindSession(ctx, r.Session); ok && h.Terminal != r.Terminal {
				if err := a.rebind(ctx, r, h); err != nil {
					errs = append(errs, err)
				}
				continue
			}
		}
		if err := a.judgeRun(ctx, r, st, now); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func (a *App) rebind(ctx context.Context, r store.Run, h agents.Handle) error {
	return a.store.Write(ctx, func(tx *store.Tx) error {
		s, err := tx.SubByID(r.SubID)
		if err != nil {
			return err
		}
		if err := bindRun(tx, s, r.ID, h, r.Session); err != nil {
			return err
		}
		return tx.AddEvent(s.TaskID, &s.ID, a.Actor, "agent.rebound", payload(map[string]any{"run": r.ID, "from": r.Terminal, "to": h.Terminal}))
	})
}

// agentWork: which observers wait to start and which runs are going now.
func (a *App) agentWork(ctx context.Context) ([][2]string, []store.Run, error) {
	var pending [][2]string
	var runs []store.Run
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		tasks, err := tx.Tasks(false)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			subs, err := tx.Subs(t.ID)
			if err != nil {
				return err
			}
			for _, s := range subs {
				st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
				if s.Status != model.SubActive || s.Phase != model.PhaseReady || st.Handler != model.HandlerAgent || !st.Observes() {
					continue
				}
				// "I'll check myself": no agent, the watcher has already called the human.
				if a.cfg.Checks[s.CheckTemplate].By == config.CheckByMe {
					continue
				}
				pending = append(pending, [2]string{t.Key(), s.Suffix})
			}
		}
		runs, err = tx.ActiveRuns()
		return err
	})
	return pending, runs, err
}

func (a *App) judgeRun(ctx context.Context, r store.Run, st agents.State, now time.Time) error {
	return a.store.Write(ctx, func(tx *store.Tx) error {
		s, err := tx.SubByID(r.SubID)
		if err != nil {
			return err
		}
		t, err := tx.TaskByID(s.TaskID)
		if err != nil {
			return err
		}
		run := fmt.Sprintf("run%d", r.ID)
		// A wait is told apart by when it began: a run may wait for me many times, a closed request blocks its key.
		since := fmt.Sprintf(":%d", st.Since.UnixMilli())
		// wait is the agent_blocked request the agent's current state calls for; any other one is stale.
		var wait, text string
		switch {
		case r.Terminal == "" && now.Sub(r.StartedAt) < agentStartGrace:
			return nil // the run is still preparing the worktree and opening the tab
		case r.Terminal == "" || !st.Live:
			msg, text := i18n.T("agent exited without a report"), i18n.T("The agent exited without reporting.")
			if r.Terminal == "" {
				msg, text = i18n.T("the run never reached a tab"), i18n.T("The agent run did not reach a tab within %s.", agentStartGrace.String())
			}
			if err := tx.FinishRun(r.ID, model.RunLost, "", msg); err != nil {
				return err
			}
			if err := tx.SetSubPhase(s.ID, model.PhaseFailed); err != nil {
				return err
			}
			if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "agent.lost", payload(map[string]any{"run": r.ID})); err != nil {
				return err
			}
			if _, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqStalled, text+" "+i18n.T("Restart: tq run %s/%s", t.Key(), s.Suffix), run); err != nil {
				return err
			}
		case st.State == agents.Blocked:
			msg := st.Msg
			if msg == "" {
				msg = st.Kind
			}
			wait, text = run+":"+msg+since, i18n.T("The agent is waiting in its tab: %s", msg)
			switch {
			case strings.Contains(msg, "trust") && s.Repo == "":
				text = i18n.T("The agent is waiting in its tab to confirm trust in the folder — confirm it there")
			case strings.Contains(msg, "trust"):
				text = i18n.T("The agent is waiting in its tab to confirm trust in the folder. To stop it asking for this repository: tq sub update %s/%s --repo %s --trust",
					t.Key(), s.Suffix, s.Repo)
			}
		case st.State == agents.Working:
			// The agent works again after a question, so I answered in the tab or from the phone.
			if q, err := tx.OpenRequest(t.ID, s.ID, model.ReqQuestion); err == nil && st.Since.After(q.CreatedAt) {
				if _, err := tx.CloseRequests(t.ID, &s.ID, model.ReqQuestion); err != nil {
					return err
				}
				if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "request.answered_in_tab", payload(map[string]any{"request": q.ID})); err != nil {
					return err
				}
			}
		case st.State == "" && now.Sub(r.StartedAt) > agentStartGrace:
			wait = run + ":start"
			text = i18n.T("The agent did not start within %s — look into the tab (a shell prompt at startup, e.g. an oh-my-zsh update?)", agentStartGrace.String())
		case (st.State == agents.Idle || st.State == agents.Done) && !st.Since.IsZero() && now.Sub(st.Since) > agentQuietAfter && !hasOpen(tx, t.ID, s.ID, model.ReqQuestion):
			wait, text = run+":quiet"+since, i18n.T("The agent is waiting for your answer in its tab")
		}
		if err := tx.CloseRequestsExcept(t.ID, &s.ID, []model.RequestKind{model.ReqAgentBlocked}, []string{wait}); err != nil || wait == "" {
			return err
		}
		_, err = tx.OpenRequestOnce(t.ID, &s.ID, model.ReqAgentBlocked, text, wait)
		return err
	})
}

func hasOpen(tx *store.Tx, taskID, subID int64, kind model.RequestKind) bool {
	_, err := tx.OpenRequest(taskID, subID, kind)
	return err == nil
}

// pickUpSessions: an open stage session tq does not drive started working, so I gave the agent a task in its tab;
// the watcher takes it as the stage's run, and the board and the agent checks see it again.
func (a *App) pickUpSessions(ctx context.Context) []error {
	var waiting []store.Subtask
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		tasks, err := tx.Tasks(false)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			subs, err := tx.Subs(t.ID)
			if err != nil {
				return err
			}
			for _, s := range subs {
				if s.Phase == model.PhaseReady || s.Phase == model.PhaseFailed {
					waiting = append(waiting, s)
				}
			}
		}
		return nil
	}); err != nil {
		return []error{err}
	}
	var errs []error
	for _, s := range waiting {
		prev, ok := a.openSession(ctx, s)
		if !ok {
			continue
		}
		// Working since before its last run ended is the agent finishing its own report, not my task.
		st, err := a.Runtime.Exec.State(ctx, prev.Terminal)
		if err != nil || st.State != agents.Working || prev.EndedAt == nil || !st.Since.After(*prev.EndedAt) {
			continue
		}
		if _, err := a.adopt(ctx, s, prev, "watcher"); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}
