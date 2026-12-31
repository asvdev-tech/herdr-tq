package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// PipelineOptions: Until — the stage every subtask reaches for the pipeline to finish, empty — the end of its
// route; Max — the task's own limit of running agents, 0 — only the board's one; Close — tidy up at Done.
type PipelineOptions struct {
	Until string
	Max   int
	Close bool
}

// PipelineCheck: errors stop the pipeline from starting, warnings are where it will wait for me.
type PipelineCheck struct {
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
}

type PipelineView struct {
	Until     string `json:"until,omitempty"`
	MaxAgents int    `json:"max_agents,omitempty"`
	CloseDone bool   `json:"close_done,omitempty"`
	Running   int    `json:"running"`
}

const pipelineActor = "pipeline"

func (a *App) CheckPipeline(ctx context.Context, taskRef string, opts PipelineOptions) (PipelineCheck, error) {
	out := PipelineCheck{Errors: []string{}, Warnings: []string{}}
	var t store.Task
	var subs []store.Subtask
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		if t, err = tx.TaskByRef(taskRef); err != nil {
			return err
		}
		subs, err = tx.Subs(t.ID)
		return err
	}); err != nil {
		return out, err
	}
	if t.Status == model.TaskDone {
		return out, usage("task %s is closed; run tq reopen first", t.Key())
	}
	key := t.Key()
	opts.Until = a.canonicalUntil(subs, opts.Until)
	active, known := 0, opts.Until == ""
	for _, s := range subs {
		r := a.cfg.Routes[s.Route]
		if r.Index(opts.Until) >= 0 {
			known = true
		}
		if s.Status != model.SubActive || a.reached(s, opts.Until) {
			continue
		}
		active++
		end := len(r) - 1
		if i := r.Index(opts.Until); i >= 0 {
			end = i
		}
		repoAsked, trustAsked := false, false
		for i := r.Index(s.Stage); i >= 0 && i < end; i++ {
			st := r[i]
			if slices.Contains(s.Skipped, st.Name) {
				continue
			}
			switch {
			case st.Handler == model.HandlerAgent && st.InWorktree() && s.Repo == "" && s.Worktree == "" && !repoAsked:
				repoAsked = true
				out.Errors = append(out.Errors, i18n.T("%s: no repository — tq sub update %s/%s --repo <path to clone>", s.Suffix, key, s.Suffix))
			case st.Requires == model.RequiresCheck && s.CheckText == "":
				out.Errors = append(out.Errors, i18n.T("%s: what to check after the release is not set — tq sub update %s/%s --check-template <name>", s.Suffix, key, s.Suffix))
			}
			switch st.Handler {
			case model.HandlerAgent:
				argv := a.cfg.AgentFor(t.Profile, st)
				if len(argv) == 0 {
					out.Errors = append(out.Errors, i18n.T("%s: profile %s has no agent command for stage %s", s.Suffix, t.Profile, st.Name))
				} else if !trustAsked && !st.Background && s.Repo != "" && agents.IsClaude(argv) && !a.repoTrusted(ctx, s.Repo) && !a.claudeTrusts(config.Expand(s.Repo)) {
					trustAsked = true
					out.Errors = append(out.Errors, i18n.T("%s: Claude does not trust %s yet and would stop at its question — tq sub update %s/%s --trust", s.Suffix, s.Repo, key, s.Suffix))
				}
			case model.HandlerHuman:
				if i > 0 {
					out.Warnings = append(out.Warnings, i18n.T("%s: stage %s waits for me", s.Suffix, stageTitle(st)))
				}
			}
		}
	}
	switch {
	case !known:
		out.Errors = append(out.Errors, i18n.T("no subtask route has stage %s", opts.Until))
	case active == 0:
		out.Errors = append(out.Errors, i18n.T("no active subtasks left to run"))
	}
	if opts.Max < 0 {
		out.Errors = append(out.Errors, i18n.T("the agent limit must be 1 or more"))
	}
	return out, nil
}

func (a *App) StartPipeline(ctx context.Context, taskRef string, opts PipelineOptions) (TaskView, PipelineCheck, error) {
	check, err := a.CheckPipeline(ctx, taskRef, opts)
	if err != nil {
		return TaskView{}, check, err
	}
	if len(check.Errors) > 0 {
		return TaskView{}, check, usage("the pipeline would stop on the way:\n- %s", strings.Join(check.Errors, "\n- "))
	}
	err = a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		subs, err := tx.Subs(t.ID)
		if err != nil {
			return err
		}
		opts.Until = a.canonicalUntil(subs, opts.Until)
		if err := tx.SetPipeline(store.Pipeline{TaskID: t.ID, Until: opts.Until, MaxAgents: opts.Max, CloseDone: opts.Close}); err != nil {
			return err
		}
		return tx.AddEvent(t.ID, nil, a.Actor, "pipeline.started", payload(map[string]any{"until": opts.Until, "max_agents": opts.Max, "close_done": opts.Close}))
	})
	if err != nil {
		return TaskView{}, check, err
	}
	if _, err := a.StartTask(ctx, taskRef); err != nil {
		return TaskView{}, check, err
	}
	err = errors.Join(a.AdvancePipelines(ctx)...)
	v, showErr := a.Show(ctx, taskRef)
	return v, check, errors.Join(err, showErr)
}

// canonicalUntil is the stage as a route spells it, so "review" from the command line matches "Review".
func (a *App) canonicalUntil(subs []store.Subtask, until string) string {
	for _, s := range subs {
		if c := canonicalStage(a.cfg.Routes[s.Route], until); a.cfg.Routes[s.Route].Index(c) >= 0 {
			return c
		}
	}
	return until
}

// StopPipeline: agents that run go on, new ones are not started, nothing is closed at Done.
func (a *App) StopPipeline(ctx context.Context, taskRef string) (TaskView, error) {
	return a.mutateTask(ctx, taskRef, func(tx *store.Tx, t *store.Task, _ TaskView) (string, map[string]any, error) {
		dropped, err := tx.DropPipeline(t.ID)
		if err != nil || !dropped {
			return "", nil, err
		}
		return "pipeline.stopped", map[string]any{}, nil
	})
}

// reached: the subtask got to until or past it; a route without until runs to its end.
func (a *App) reached(s store.Subtask, until string) bool {
	r := a.cfg.Routes[s.Route]
	if r.Index(until) < 0 {
		until = r[len(r)-1].Name
	}
	return model.Dep{On: s.Suffix, Until: until, OnRoute: r, OnStage: s.Stage, OnStatus: s.Status}.Satisfied()
}

type finished struct {
	t     store.Task
	until string
	since time.Time // the pipeline start: one request per run of it
}

// AdvancePipelines starts what pipelines can start now, finishes those whose subtasks all got there and
// closes subtasks at Done. Runs are claimed in the transaction that counts them, so passes keep the limits.
func (a *App) AdvancePipelines(ctx context.Context) []error {
	if a.Runtime == nil || a.Runtime.Exec == nil || !a.anyPipeline(ctx) {
		return nil
	}
	p := a.as(pipelineActor)
	var claims []claim
	var done []finished
	var closes []moved
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		pipes, err := tx.Pipelines()
		if err != nil || len(pipes) == 0 {
			return err
		}
		runs, err := tx.ActiveRuns()
		if err != nil {
			return err
		}
		running := len(runs)
		for _, pl := range pipes {
			t, err := tx.TaskByID(pl.TaskID)
			if err != nil {
				return err
			}
			if t.Status == model.TaskDone {
				if _, err := tx.DropPipeline(t.ID); err != nil {
					return err
				}
				continue
			}
			subs, err := tx.Subs(t.ID)
			if err != nil {
				return err
			}
			open := false // a subtask that may still need closing at Done
			for _, s := range subs {
				switch {
				case s.Status == model.SubActive:
					open = true
				case pl.CloseDone && s.Status == model.SubDone && (s.Worktree != "" || s.Space != ""):
					open = true
					closes = append(closes, moved{t.Key(), s.Suffix, s.Stage})
				}
			}
			if !pl.On() && !open {
				if _, err := tx.DropPipeline(t.ID); err != nil {
					return err
				}
				continue
			}
			if !pl.On() || t.PausedUntil != nil && t.PausedUntil.After(a.store.Now()) {
				continue
			}
			if a.pipelineDone(subs, pl.Until) {
				// Kept while it closes subtasks: with until before Done they get there after the finish.
				if pl.CloseDone {
					err = tx.FinishPipeline(t.ID)
				} else {
					_, err = tx.DropPipeline(t.ID)
				}
				if err != nil {
					return err
				}
				if err := tx.AddEvent(t.ID, nil, pipelineActor, "pipeline.finished", payload(map[string]any{"until": pl.Until})); err != nil {
					return err
				}
				done = append(done, finished{t, pl.Until, pl.StartedAt})
				continue
			}
			mine := taskRuns(runs, subs)
			room := func() bool { return a.withinLimits(pl, running, mine) }
			waiting, ready, err := p.pipelineCandidates(tx, t, subs, pl.Until)
			if err != nil {
				return err
			}
			for _, s := range waiting {
				if !room() {
					break
				}
				c, ok, err := p.claim(tx, t, s)
				if err != nil {
					return err
				}
				if ok {
					claims = append(claims, c)
					running, mine = running+1, mine+1
				}
			}
			for _, s := range ready {
				next, _ := a.cfg.Routes[s.Route].Next(s.Stage, s.Skipped)
				starts := next.Handler == model.HandlerAgent && next.StartAfter == ""
				if starts && !room() {
					continue
				}
				if _, err := p.moveTx(tx, t, s, next.Name, i18n.T("pipeline: dependencies are done")); err != nil {
					return err
				}
				if !starts {
					continue
				}
				if s, err = tx.SubByID(s.ID); err != nil {
					return err
				}
				if t, err = tx.TaskByID(t.ID); err != nil {
					return err
				}
				c, ok, err := p.claim(tx, t, s)
				if err != nil {
					return err
				}
				if ok {
					claims = append(claims, c)
					running, mine = running+1, mine+1
				}
			}
		}
		return nil
	})
	if err != nil {
		return []error{i18n.Errorf("pipeline: %w", err)}
	}
	var errs []error
	for _, c := range claims {
		if _, err := p.launch(ctx, c, startContinue, ""); err != nil {
			p.startFailed(ctx, c.t.Key(), c.s.Suffix, c.s.Stage, err)
		}
	}
	for _, f := range done {
		if err := a.pipelineFinished(ctx, f); err != nil {
			errs = append(errs, i18n.Errorf("%s: pipeline: %w", f.t.Key(), err))
		}
	}
	for _, c := range closes {
		if err := p.closeDone(ctx, c); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// closeDone: what keeps a Done subtask open (unsaved work in a worktree) is asked once, the subtask stays.
func (a *App) closeDone(ctx context.Context, m moved) error {
	_, err := a.StopAgents(ctx, m.task, m.suffix)
	var bad *UsageError
	if !errors.As(err, &bad) {
		return err
	}
	return a.store.Write(ctx, func(tx *store.Tx) error {
		t, s, err := a.taskSub(tx, m.task, m.suffix)
		if err != nil {
			return err
		}
		_, err = tx.OpenRequestOnce(t.ID, &s.ID, model.ReqNotClosed, i18n.T("%s/%s is done, but its agent is left open: %v", m.task, m.suffix, bad), "close:"+bad.Error())
		return err
	})
}

// anyPipeline lets the many callers skip the write, which would also make the board refresh.
func (a *App) anyPipeline(ctx context.Context) bool {
	var some bool
	a.store.Read(ctx, func(tx *store.Tx) error {
		pipes, err := tx.Pipelines()
		some = len(pipes) > 0
		return err
	})
	return some
}

// claim: a subtask that cannot start asks me and leaves the other pipelines alone.
func (a *App) claim(tx *store.Tx, t store.Task, s store.Subtask) (claim, bool, error) {
	c, err := a.claimRun(tx, t, s)
	var bad *UsageError
	if !errors.As(err, &bad) {
		return c, err == nil, err
	}
	_, err = tx.OpenRequestOnce(t.ID, &s.ID, model.ReqStalled, i18n.T("Could not start the agent of stage %s: %v. To start it: tq run %s/%s", s.Stage, bad, t.Key(), s.Suffix), "autostart:"+s.Stage)
	return claim{}, false, err
}

func (a *App) pipelineDone(subs []store.Subtask, until string) bool {
	some := false
	for _, s := range subs {
		if s.Status == model.SubCancelled {
			continue
		}
		some = true
		if !a.reached(s, until) {
			return false
		}
	}
	return some
}

// pipelineCandidates: waiting — at an agent stage not started since the subtask came to it (an autostart
// held back by the limit, a move by hand); ready — in the first stage with all dependencies done.
func (a *App) pipelineCandidates(tx *store.Tx, t store.Task, subs []store.Subtask, until string) (waiting, ready []store.Subtask, err error) {
	latest, err := tx.LatestRuns(t.ID)
	if err != nil {
		return nil, nil, err
	}
	siblings := map[int64]store.Subtask{}
	for _, s := range subs {
		siblings[s.ID] = s
	}
	for _, s := range subs {
		if s.Status != model.SubActive || a.reached(s, until) {
			continue
		}
		r := a.cfg.Routes[s.Route]
		st, _ := r.Stage(s.Stage)
		if st.Handler == model.HandlerAgent && st.StartAfter == "" && s.Phase == model.PhaseReady {
			if run, ok := latest[s.ID]; ok && run.Stage == s.Stage && !run.StartedAt.Before(s.StageEnteredAt) {
				continue
			}
			switch _, err := tx.OpenRequest(t.ID, s.ID, model.ReqStalled); {
			case err == nil:
				continue // a start that failed waits for me
			case !errors.Is(err, store.ErrNotFound):
				return nil, nil, err
			}
			waiting = append(waiting, s)
			continue
		}
		if r.Index(s.Stage) != 0 || st.Handler != model.HandlerHuman {
			continue
		}
		if _, ok := r.Next(s.Stage, s.Skipped); !ok {
			continue
		}
		deps, err := a.depsOf(tx, s, siblings)
		if err != nil {
			return nil, nil, err
		}
		blocked := false
		for _, d := range deps {
			blocked = blocked || !d.Satisfied()
		}
		if !blocked {
			ready = append(ready, s)
		}
	}
	return waiting, ready, nil
}

// pipelineRoom: an autostart in a pipeline task waits while a limit is full; the pipeline starts it later.
func (a *App) pipelineRoom(tx *store.Tx, t store.Task) (bool, error) {
	pl, err := tx.PipelineOf(t.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && !pl.On() {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	runs, err := tx.ActiveRuns()
	if err != nil {
		return false, err
	}
	subs, err := tx.Subs(t.ID)
	if err != nil {
		return false, err
	}
	return a.withinLimits(pl, len(runs), taskRuns(runs, subs)), nil
}

func (a *App) withinLimits(pl store.Pipeline, running, mine int) bool {
	return running < a.cfg.Pipeline.MaxAgents && (pl.MaxAgents == 0 || mine < pl.MaxAgents)
}

func taskRuns(runs []store.Run, subs []store.Subtask) int {
	n := 0
	for _, r := range runs {
		if slices.ContainsFunc(subs, func(s store.Subtask) bool { return s.ID == r.SubID }) {
			n++
		}
	}
	return n
}

// pipelineFinished tells the task session to sum up, or me when no session is open; with a final subtask
// it is that subtask's job, and its result already comes to me.
func (a *App) pipelineFinished(ctx context.Context, f finished) error {
	var results string
	final := false
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		v, err := a.taskView(tx, f.t)
		if err != nil {
			return err
		}
		subs, err := tx.Subs(f.t.ID)
		if err != nil {
			return err
		}
		final = slices.ContainsFunc(subs, func(s store.Subtask) bool { return s.Final && s.Status != model.SubCancelled })
		results, err = a.subResults(tx, v, subs, 0)
		return err
	}); err != nil || final {
		return err
	}
	until := f.until
	if until == "" {
		until = i18n.T("the end of their routes")
	}
	text := i18n.T("The pipeline of task %s is finished: every subtask got to %s.", f.t.Key(), until) + "\n\n" + results + "\n" +
		i18n.T("Sum up: check that together the subtasks do what the task asked, and tell me what is left. Details: `tq show %s`.", f.t.Key())
	if tab := a.sessionTab(ctx, f.t); tab != "" && a.Runtime.Exec.Send(ctx, tab, text) == nil {
		return nil
	}
	return a.store.Write(ctx, func(tx *store.Tx) error {
		_, err := tx.OpenRequestOnce(f.t.ID, nil, model.ReqPipelineDone, text, "pipeline:"+f.since.Format(time.RFC3339Nano))
		return err
	})
}
