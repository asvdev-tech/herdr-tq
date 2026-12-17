package app

import (
	"context"
	"fmt"
	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
	"slices"
	"strings"
)

// runFor finds an agent run by number or by the directory the agent called tq from.
func (a *App) runFor(tx *store.Tx, runID int64, cwd string) (store.Run, store.Subtask, store.Task, error) {
	var run store.Run
	var s store.Subtask
	var t store.Task
	var err error
	if runID > 0 {
		if run, err = tx.RunByID(runID); err != nil {
			return run, s, t, i18n.Errorf("run %d: %w", runID, err)
		}
		s, err = tx.SubByID(run.SubID)
	} else {
		if s, err = tx.SubByWorktree(cwd); err != nil {
			return run, s, t, usage("cannot tell whose run this is: directory %s is not a subtask worktree — add --run <number>", cwd)
		}
		if run, err = tx.ActiveRun(s.ID); err != nil {
			return run, s, t, usage("subtask %s has no active agent run", s.Suffix)
		}
	}
	if err != nil {
		return run, s, t, err
	}
	t, err = tx.TaskByID(s.TaskID)
	return run, s, t, err
}

type Reported struct {
	Task     TaskView `json:"task"`
	Suffix   string   `json:"suffix"`
	To       string   `json:"to,omitempty"`
	Terminal string   `json:"terminal,omitempty"` // where the next stage's agent was started
}

// Report: the agent finished the stage. success/pass move on, fail/degraded become a request to me. On a push
// stage's success it also records the default-branch commit: commit, or the worktree HEAD when empty.
func (a *App) Report(ctx context.Context, runID int64, cwd string, outcome model.Outcome, summary, commit string) (Reported, error) {
	pushed, err := a.pushedCommits(ctx, runID, cwd, outcome, commit)
	if err != nil {
		return Reported{}, err
	}
	var out Reported
	var reporter string
	var finished store.Run
	var route string
	err = a.store.Write(ctx, func(tx *store.Tx) error {
		run, s, t, err := a.runFor(tx, runID, cwd)
		if err != nil {
			return err
		}
		if run.Status != model.RunRunning {
			return usage("run %d has already finished (%s)", run.ID, run.Status)
		}
		cur, _ := a.cfg.Routes[s.Route].Stage(run.Stage)
		if !slices.Contains(cur.Outcomes(), outcome) {
			return usage("outcomes at stage %s: %s", run.Stage, joinOutcomes(cur.Outcomes()))
		}
		ok := outcome.OK()
		if outcome == model.Success && s.Stage == run.Stage {
			next, has := a.cfg.Routes[s.Route].Next(s.Stage, s.Skipped)
			hasPR, err := tx.SubHasPR(s.ID)
			if err != nil {
				return err
			}
			if has && next.Until == model.UntilPRsMerged && !hasPR {
				return usage("the next stage %s waits for a PR merge, but no PR is linked: open a PR and run tq link pr <link>, then tq report again. If there will be no PR, run tq report fail with the reason", next.Name)
			}
		}
		for _, c := range pushed {
			if err := tx.SetCommit(t.ID, s.ID, c); err != nil {
				return err
			}
			if err := tx.AddEvent(t.ID, &s.ID, model.AgentActor(run.ID), "commit.pushed", payload(map[string]any{"repo": c.Repo, "sha": c.SHA, "branch": c.Branch})); err != nil {
				return err
			}
		}
		status := model.RunSucceeded
		if !ok && outcome != model.Changes {
			status = model.RunFailed
		}
		if err := tx.FinishRun(run.ID, status, outcome, summary); err != nil {
			return err
		}
		// The agent has reported, so it no longer waits for an answer in its tab.
		if _, err := tx.CloseRequests(s.TaskID, &s.ID, model.ReqAgentBlocked); err != nil {
			return err
		}
		actor := model.AgentActor(run.ID)
		reporter = actor
		finished, finished.Outcome, route = run, outcome, s.Route
		if err := tx.AddEvent(t.ID, &s.ID, actor, "agent.reported", payload(map[string]any{"run": run.ID, "outcome": outcome, "summary": summary})); err != nil {
			return err
		}
		out.Suffix = s.Suffix
		st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
		if outcome == model.Changes && s.Stage == run.Stage {
			rounds, err := tx.CountRuns(s.ID, run.Stage, model.Changes)
			if err != nil {
				return err
			}
			if st.MaxRounds > 0 && rounds > st.MaxRounds {
				if err := tx.SetSubPhase(s.ID, model.PhaseFailed); err != nil {
					return err
				}
				_, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqRounds, i18n.T("%d rounds of \"%s\", comments remain: %s — decide what next", rounds, s.Stage, summary), fmt.Sprintf("run:%d", run.ID))
				if err != nil {
					return err
				}
			} else {
				res, err := a.as(actor).moveTx(tx, t, s, st.OnChanges, summary)
				if err != nil {
					return err
				}
				out.To = res.To
			}
		} else if ok {
			// In a watcher stage (Review) the agent handled comments: the merge closes the stage, not the report.
			if next, has := a.cfg.Routes[s.Route].Next(s.Stage, s.Skipped); has && s.Stage == run.Stage && st.Handler == model.HandlerAgent {
				res, err := a.as(actor).moveTx(tx, t, s, next.Name, summary) // a move by report is the agent's action
				if err != nil {
					return err
				}
				out.To = res.To
				if next.Handler == model.HandlerHuman {
					if _, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqResult, i18n.T("Look at the result: %s", summary), fmt.Sprintf("run:%d", run.ID)); err != nil {
						return err
					}
				}
			}
		} else {
			if err := tx.SetSubPhase(s.ID, model.PhaseFailed); err != nil {
				return err
			}
			kind := model.ReqFailure
			if outcome == model.Degraded {
				kind = model.ReqDegradation
			}
			if _, err := tx.OpenRequestOnce(t.ID, &s.ID, kind, summary, ""); err != nil {
				return err
			}
		}
		out.Task, err = a.taskView(tx, t)
		return err
	})
	if err != nil {
		return out, err
	}
	defer a.closeOneOff(ctx, route, finished)
	if out.To == "" {
		return out, nil
	}
	// The next stage is an agent again: start it right away, the pipeline does not wait for me.
	next, _ := a.cfg.Routes[out.Task.routeOf(out.Suffix)].Stage(out.To)
	if next.Handler == model.HandlerAgent && next.StartAfter == "" {
		started, err := a.as(reporter).StartAgent(ctx, out.Task.Key, out.Suffix) // started by the agent's report, not by me
		if err != nil {
			a.store.Write(ctx, func(tx *store.Tx) error {
				t, s, e := a.taskSub(tx, out.Task.Key, out.Suffix)
				if e != nil {
					return e
				}
				_, e = tx.OpenRequestOnce(t.ID, &s.ID, model.ReqStalled, i18n.T("Could not start the agent of stage %s: %v. To start it: tq run %s/%s", out.To, err, out.Task.Key, out.Suffix), "autostart:"+out.To)
				return e
			})
			return out, nil
		}
		out.Task, out.Terminal = started.Task, started.Terminal
	}
	return out, nil
}

// Ask is an agent's question to me: a "needs me" request; the answer from the board goes to its terminal.
func (a *App) Ask(ctx context.Context, runID int64, cwd, text string) (int64, error) {
	var id int64
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		run, s, t, err := a.runFor(tx, runID, cwd)
		if err != nil {
			return err
		}
		if id, err = tx.InsertQuestion(t.ID, s.ID, run.ID, text); err != nil {
			return err
		}
		return tx.AddEvent(t.ID, &s.ID, model.AgentActor(run.ID), "agent.asked", payload(map[string]any{"request": id, "text": text}))
	})
	return id, err
}

// LinkPR: the agent opened a PR; it shows on the board right away, without waiting for the watcher.
func (a *App) LinkPR(ctx context.Context, runID int64, cwd, url string) (TaskView, error) {
	var out TaskView
	ref, ok := model.ParsePR(url)
	if !ok {
		return out, usage("PR link: Bitbucket …/projects/X/repos/Y/pull-requests/N, GitLab …/-/merge_requests/N or GitHub …/pull/N")
	}
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		_, s, t, err := a.runFor(tx, runID, cwd)
		if err != nil {
			return err
		}
		p := store.PR{Repo: ref.RepoPath(), Number: ref.Number, URL: url, State: "open", CI: "none"}
		if err := tx.UpsertPR(t.ID, &s.ID, p, "agent"); err != nil {
			return err
		}
		if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "pr.linked", payload(map[string]any{"url": url})); err != nil {
			return err
		}
		out, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

func closeAll(tx *store.Tx, t store.Task, s store.Subtask, kinds []model.RequestKind) error {
	for _, k := range kinds {
		if _, err := tx.CloseRequests(t.ID, &s.ID, k); err != nil {
			return err
		}
	}
	return nil
}

// resumeForReview brings back the code author with review comments or failed CI when its tab was closed:
// Claude continues its old session, another agent starts over with the stage brief.
func (a *App) resumeForReview(ctx context.Context, w wake) error {
	t, s, prev := w.task, w.sub, *w.resume
	st, _ := a.cfg.Routes[s.Route].Stage(prev.Stage)
	argv := a.cfg.AgentFor(t.Profile, st)
	if len(argv) == 0 || s.Worktree == "" {
		return nil // nothing to start with, the request to me stays
	}
	run, err := a.insertRun(ctx, s.ID, s.Stage, strings.Join(argv, " "))
	if err != nil {
		return err
	}
	// The author's session was opened by hand (tq does not know the tab): wake it instead of starting a copy.
	if term := a.untrackedAgent(ctx, s); term != "" {
		if err := a.Runtime.Exec.Send(ctx, term, w.text); err != nil {
			return a.failStart(ctx, t, s, run.ID, err)
		}
		return a.store.Write(ctx, func(tx *store.Tx) error {
			if err := bindRun(tx, s, run.ID, agents.Handle{Terminal: term}, prev.Session); err != nil {
				return err
			}
			if err := closeAll(tx, t, s, w.reasons); err != nil {
				return err
			}
			return tx.AddEvent(t.ID, &s.ID, a.Actor, "agent.woken", payload(map[string]any{"run": run.ID, "terminal": term, "reason": w.reasons, "adopted": true}))
		})
	}
	text := w.text
	if !agents.IsClaude(argv) || prev.Session == "" { // the session cannot be continued, so the agent needs the whole brief
		brief, err := a.brief(ctx, t, s, st, run.ID, s.Worktree, s.Branch)
		if err != nil {
			return a.failStart(ctx, t, s, run.ID, err)
		}
		text = brief + "\n\n" + w.text
	}
	h, session, err := a.openTab(ctx, t, s, st, s.Worktree, prev.Session, text)
	if err != nil {
		return a.failStart(ctx, t, s, run.ID, err)
	}
	return a.store.Write(ctx, func(tx *store.Tx) error {
		if err := bindRun(tx, s, run.ID, h, session); err != nil {
			return err
		}
		if err := closeAll(tx, t, s, w.reasons); err != nil {
			return err
		}
		return tx.AddEvent(t.ID, &s.ID, a.Actor, "agent.resumed", payload(map[string]any{"run": run.ID, "terminal": h.Terminal, "reason": w.reasons}))
	})
}

// pushedCommits are the push stage's commits per subtask worktree; nothing for other stages or non-success.
func (a *App) pushedCommits(ctx context.Context, runID int64, cwd string, outcome model.Outcome, commit string) ([]store.Commit, error) {
	var st model.Stage
	var ws []store.Worktree
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		run, s, _, err := a.runFor(tx, runID, cwd)
		if err != nil {
			return err
		}
		if run.Status != model.RunRunning || s.Stage != run.Stage {
			return nil // the report will refuse by itself, or the stage changed and the commit is not its
		}
		st, _ = a.cfg.Routes[s.Route].Stage(run.Stage)
		extra, err := tx.TaskWorktrees(s.TaskID)
		ws = trees(s, extra[s.ID])
		return err
	}); err != nil {
		return nil, err
	}
	if !st.Push || outcome != model.Success {
		if commit != "" {
			return nil, usage("--commit is only for success of a stage with push")
		}
		return nil, nil
	}
	var out []store.Commit
	for i, w := range ws {
		if !dirExists(w.Path) || (commit != "" && i > 0) {
			continue
		}
		repo, sha, branch, err := a.git().Pushed(ctx, w.Path, commit)
		if err != nil {
			return nil, usage("%v", err)
		}
		out = append(out, store.Commit{Repo: repo, SHA: sha, Branch: branch})
	}
	if len(out) == 0 {
		return nil, usage("stage %s pushes to the default branch, but the subtask has no worktree", st.Name)
	}
	return out, nil
}

func joinOutcomes(os []model.Outcome) string {
	names := make([]string, len(os))
	for i, o := range os {
		names[i] = string(o)
	}
	return strings.Join(names, " | ")
}
