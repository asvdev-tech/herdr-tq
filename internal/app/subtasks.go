package app

import (
	"context"
	"errors"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
	"slices"
	"strings"
)

type SubSpec struct {
	Suffix string
	Title  string
	Route  string
	Repo   string
	Skip   []string
	After  []string
	Note   string // what was decided: goes into the briefs of the subtask's agents
	Final  bool
}

type SubCreated struct {
	Task    TaskView `json:"task"`
	Suffix  string   `json:"suffix"`
	Created bool     `json:"created"`
}

func (a *App) AddSub(ctx context.Context, taskRef string, spec SubSpec) (SubCreated, error) {
	out := SubCreated{}
	var err error
	if spec.Repo, err = optRepoPath(spec.Repo); err != nil {
		return out, err
	}
	err = a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		sub, created, err := a.addSubTx(tx, t, spec)
		if err != nil {
			return err
		}
		out.Suffix, out.Created = sub.Suffix, created
		out.Task, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

// addSubTx never creates twice: the same subtask with the same title is returned.
func (a *App) addSubTx(tx *store.Tx, t store.Task, spec SubSpec) (store.Subtask, bool, error) {
	spec.Suffix = strings.ToLower(strings.TrimSpace(spec.Suffix))
	spec.Title = strings.TrimSpace(spec.Title)
	if !suffixRe.MatchString(spec.Suffix) {
		return store.Subtask{}, false, usage("suffix %q: lowercase Latin letters, digits and hyphens, up to %d characters", spec.Suffix, maxSuffix)
	}
	if spec.Title == "" {
		return store.Subtask{}, false, usage("subtask title required")
	}
	if spec.Route == "" {
		spec.Route = a.cfg.DefaultRoute
	}
	route, ok := a.cfg.Routes[spec.Route]
	if !ok {
		return store.Subtask{}, false, usage("no route %q in the config", spec.Route)
	}
	for i, sk := range spec.Skip {
		spec.Skip[i] = canonicalStage(route, sk)
		if st, ok := route.Stage(spec.Skip[i]); !ok || !st.Optional {
			return store.Subtask{}, false, usage("stage %q cannot be skipped in route %s", sk, spec.Route)
		}
	}
	deps, err := parseAfter(spec.After)
	if err != nil {
		return store.Subtask{}, false, err
	}
	if t.Status == model.TaskDone {
		return store.Subtask{}, false, usage("task %s is closed; run tq reopen first", t.Key())
	}

	existing, err := tx.SubBySuffix(t.ID, spec.Suffix)
	switch {
	case err == nil:
		if existing.Title != spec.Title {
			return existing, false, usage("subtask %s/%s already exists with another title: %q", t.Key(), spec.Suffix, existing.Title)
		}
		return existing, false, nil
	case !errors.Is(err, store.ErrNotFound):
		return existing, false, err
	}

	if route.NeedsRepo() && spec.Repo == "" {
		return store.Subtask{}, false, errNoRepo(spec.Route)
	}

	first := route.First()
	sub := store.Subtask{
		TaskID: t.ID, Suffix: spec.Suffix, Title: spec.Title, Route: spec.Route, Stage: first.Name,
		Phase: model.EntryPhase(first), Status: model.SubActive, Skipped: spec.Skip, Repo: spec.Repo,
		Note: strings.TrimSpace(spec.Note),
	}
	if name := a.cfg.DefaultCheckFor(t.Profile); name != "" && route.Requires(model.RequiresCheck) {
		sub.CheckText, sub.CheckTemplate = strings.TrimSpace(a.cfg.Checks[name].Text), name
	}
	sub, err = tx.InsertSub(sub)
	if err != nil {
		return sub, false, err
	}
	if err := a.setFinal(tx, t, sub, spec.Final); err != nil {
		return sub, false, err
	}
	sub.Final = spec.Final
	for _, d := range deps {
		if err := a.addDep(tx, t, sub, d.on, d.until); err != nil {
			return sub, false, err
		}
	}
	err = tx.AddEvent(t.ID, &sub.ID, a.Actor, "sub.created", payload(map[string]any{"title": spec.Title, "route": spec.Route}))
	return sub, true, err
}

func errNoRepo(route string) error {
	return usage("route %s works with code — the subtask needs a repository: a local clone (--repo)", route)
}

type afterSpec struct{ on, until string }

// parseAfter: "a" means after the last stage of a's route, "a:Observation" after a reaches Observation.
func parseAfter(items []string) ([]afterSpec, error) {
	var out []afterSpec
	for _, it := range items {
		on, until, _ := strings.Cut(strings.TrimSpace(it), ":")
		on = strings.ToLower(on)
		if !suffixRe.MatchString(on) {
			return nil, usage("dependency %q: expected suffix or suffix:Stage", it)
		}
		out = append(out, afterSpec{on, until})
	}
	return out, nil
}

func (a *App) addDep(tx *store.Tx, t store.Task, sub store.Subtask, on, until string) error {
	if on == sub.Suffix {
		return usage("a subtask cannot depend on itself")
	}
	other, err := tx.SubBySuffix(t.ID, on)
	if err != nil {
		return err
	}
	if other.Final {
		return usage("%s is the final subtask: it waits for all the others, nothing can wait for it", on)
	}
	route := a.cfg.Routes[other.Route]
	if until == "" {
		until = route[len(route)-1].Name
	}
	if until = canonicalStage(route, until); route.Index(until) < 0 {
		return usage("%s has no stage %s (route %s)", on, until, other.Route)
	}
	if err := a.checkNoCycle(tx, sub.ID, other.ID); err != nil {
		return err
	}
	if err := tx.AddDep(sub.ID, other.ID, until); err != nil {
		return err
	}
	return tx.AddEvent(t.ID, &sub.ID, a.Actor, "dep.added", payload(map[string]any{"on": on, "until": until}))
}

func (a *App) dropDep(tx *store.Tx, t store.Task, sub store.Subtask, on string) error {
	on = strings.ToLower(strings.TrimSpace(on))
	other, err := tx.SubBySuffix(t.ID, on)
	if err != nil {
		return err
	}
	ok, err := tx.DeleteDep(sub.ID, other.ID)
	if err != nil {
		return err
	}
	if !ok {
		return usage("%s does not depend on %s", sub.Suffix, on)
	}
	return tx.AddEvent(t.ID, &sub.ID, a.Actor, "dep.removed", payload(map[string]any{"on": on}))
}

func (a *App) checkNoCycle(tx *store.Tx, from, to int64) error {
	seen := map[int64]bool{}
	stack := []int64{to}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == from {
			return usage("the dependency creates a cycle")
		}
		if seen[cur] {
			continue
		}
		seen[cur] = true
		rows, err := tx.Deps(cur)
		if err != nil {
			return err
		}
		for _, r := range rows {
			stack = append(stack, r.DependsOn)
		}
	}
	return nil
}

type MoveOutcome struct {
	Task        TaskView          `json:"task"`
	Suffix      string            `json:"suffix"`
	From        string            `json:"from"`
	To          string            `json:"to"`
	Violations  []model.Violation `json:"violations,omitempty"`
	Effects     []model.Effect    `json:"effects,omitempty"`
	TaskStarted bool              `json:"task_started,omitempty"`
}

func (a *App) taskSub(tx *store.Tx, taskRef, suffix string) (store.Task, store.Subtask, error) {
	t, err := tx.TaskByRef(taskRef)
	if err != nil {
		return t, store.Subtask{}, err
	}
	s, err := tx.SubBySuffix(t.ID, suffix)
	return t, s, err
}

// MoveSub is a manual move; starting the new stage's agent is up to the CLI and the board (start_agent effect).
func (a *App) MoveSub(ctx context.Context, taskRef, suffix, target, reason string) (MoveOutcome, error) {
	var out MoveOutcome
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, s, err := a.taskSub(tx, taskRef, suffix)
		if err != nil {
			return err
		}
		if out, err = a.moveTx(tx, t, s, target, reason); err != nil {
			return err
		}
		if t, err = tx.TaskByID(t.ID); err != nil { // the move may have started the task
			return err
		}
		out.Task, err = a.taskView(tx, t)
		return err
	})
	if err == nil && out.TaskStarted {
		out.Task, err = a.syncTicket(ctx, out.Task, ticketStart)
	}
	if err == nil {
		a.AdvancePipelines(ctx)
	}
	return out, err
}

func (a *App) moveTx(tx *store.Tx, t store.Task, s store.Subtask, target, reason string) (MoveOutcome, error) {
	var out MoveOutcome
	if t.Status == model.TaskDone {
		return out, usage("task %s is closed; run tq reopen first", t.Key())
	}
	route := a.cfg.Routes[s.Route]
	target = canonicalStage(route, target)
	all, err := tx.Subs(t.ID)
	if err != nil {
		return out, err
	}
	siblings := map[int64]store.Subtask{}
	for _, x := range all {
		siblings[x.ID] = x
	}
	deps, err := a.depsOf(tx, s, siblings)
	if err != nil {
		return out, err
	}
	run, err := tx.ActiveRun(s.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return out, err
	}
	running := err == nil
	hasPR, err := tx.SubHasPR(s.ID)
	if err != nil {
		return out, err
	}
	res, err := model.PlanMove(route, model.Sub{
		Stage: s.Stage, Phase: s.Phase, Status: s.Status, HasCheck: s.CheckText != "", HasPR: hasPR, HasActiveRun: running,
	}, deps, target, reason)
	if err != nil {
		return out, err
	}
	out.Suffix, out.From, out.To, out.Violations, out.Effects = s.Suffix, s.Stage, res.Stage, res.Violations, res.Effects
	if running && slices.Contains(res.Effects, model.EffectStopRun) {
		// The agent tab stays open: it may hold context I need. The run no longer waits for a report.
		if err := tx.FinishRun(run.ID, model.RunCancelled, model.OutcomeMoved, reason); err != nil {
			return out, err
		}
	}
	s.Stage, s.Phase, s.Status = res.Stage, res.Phase, res.Status
	if err := tx.UpdateSubStage(s); err != nil {
		return out, err
	}
	closed, err := tx.CancelSubRequests(s.ID)
	if err != nil {
		return out, err
	}
	if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "sub.moved", payload(map[string]any{
		"from": out.From, "to": out.To, "reason": reason, "violations": res.Violations, "requests_closed": closed,
	})); err != nil {
		return out, err
	}
	if t.Status == model.TaskBacklog && model.StartsTask(route, out.From, out.To) {
		t.Status = model.TaskInProgress
		if err := tx.UpdateTask(t); err != nil {
			return out, err
		}
		if err := tx.AddEvent(t.ID, nil, a.Actor, "task.started", payload(map[string]any{"by": s.Suffix})); err != nil {
			return out, err
		}
		out.TaskStarted = true
	}
	return out, nil
}

type CheckSpec struct {
	Template string
	Text     *string
}

// canonicalStage lets a stage be written in any case.
func canonicalStage(r model.Route, name string) string {
	for _, s := range r {
		if strings.EqualFold(s.Name, name) {
			return s.Name
		}
	}
	return name
}

func (a *App) CancelSub(ctx context.Context, taskRef, suffix, reason string) (TaskView, error) {
	var out TaskView
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, s, err := a.taskSub(tx, taskRef, suffix)
		if err != nil {
			return err
		}
		if s.Status == model.SubCancelled {
			out, err = a.taskView(tx, t)
			return err
		}
		// As on a move: the agent tab stays open, but the run no longer waits for a report, nor questions for answers.
		switch run, err := tx.ActiveRun(s.ID); {
		case err == nil:
			if err := tx.FinishRun(run.ID, model.RunCancelled, model.OutcomeMoved, reason); err != nil {
				return err
			}
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
		s.Status, s.Phase = model.SubCancelled, model.PhaseIdle
		if err := tx.UpdateSubStage(s); err != nil {
			return err
		}
		if _, err := tx.CancelSubRequests(s.ID); err != nil {
			return err
		}
		if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "sub.cancelled", payload(map[string]any{"reason": reason})); err != nil {
			return err
		}
		out, err = a.taskView(tx, t)
		return err
	})
	if err == nil {
		a.AdvancePipelines(ctx) // what waited for the cancelled subtask may go now
	}
	return out, err
}

// SubPatch is what to change in a subtask; nil and empty fields are left alone.
type SubPatch struct {
	Title, Note, Repo *string
	Trust             bool // trust Repo, or without it the subtask's repository, so the agent is not asked
	Order             *int
	After             []string
	DropAfter         []string // dependencies to remove; applied before After
	Check             *CheckSpec
	Final             *bool
}

// UpdateSub changes a subtask in one transaction: all of the patch or nothing.
func (a *App) UpdateSub(ctx context.Context, taskRef, suffix string, p SubPatch) (TaskView, error) {
	deps, err := parseAfter(p.After)
	if err != nil {
		return TaskView{}, err
	}
	repo := ""
	if p.Repo != nil {
		if repo, err = gitRepoPath(*p.Repo); err != nil {
			return TaskView{}, err
		}
	}
	var out TaskView
	err = a.store.Write(ctx, func(tx *store.Tx) error {
		t, s, err := a.taskSub(tx, taskRef, suffix)
		if err != nil {
			return err
		}
		event := func(kind string, data map[string]any) error {
			return tx.AddEvent(t.ID, &s.ID, a.Actor, kind, payload(data))
		}
		if p.Title != nil {
			title := strings.TrimSpace(*p.Title)
			if title == "" {
				return usage("subtask title required")
			}
			if err := tx.SetSubTitle(s.ID, title); err != nil {
				return err
			}
			if err := event("sub.renamed", map[string]any{"title": title}); err != nil {
				return err
			}
		}
		if p.Note != nil {
			if err := tx.SetSubNote(s.ID, strings.TrimSpace(*p.Note)); err != nil {
				return err
			}
			if err := event("sub.note", map[string]any{}); err != nil {
				return err
			}
		}
		if p.Repo != nil {
			if err := a.setRepo(tx, s, repo, p.Trust); err != nil {
				return err
			}
			if err := event("sub.repo", map[string]any{"repo": repo}); err != nil {
				return err
			}
		} else if p.Trust {
			if s.Repo == "" {
				return usage("subtask %s/%s has no repository to trust: tq sub update %s/%s --repo <path to clone> --trust", t.Key(), s.Suffix, t.Key(), s.Suffix)
			}
			if err := tx.TrustRepo(s.Repo); err != nil {
				return err
			}
			if err := event("sub.trusted", map[string]any{"repo": s.Repo}); err != nil {
				return err
			}
		}
		for _, on := range p.DropAfter {
			if err := a.dropDep(tx, t, s, on); err != nil {
				return err
			}
		}
		for _, d := range deps {
			if err := a.addDep(tx, t, s, d.on, d.until); err != nil {
				return err
			}
		}
		if p.Final != nil {
			if err := a.setFinal(tx, t, s, *p.Final); err != nil {
				return err
			}
		}
		if p.Check != nil {
			text, template, err := a.checkOf(s, *p.Check)
			if err != nil {
				return err
			}
			if err := tx.UpdateSubCheck(s.ID, text, template); err != nil {
				return err
			}
			if err := event("sub.check", map[string]any{"template": template, "text": text}); err != nil {
				return err
			}
		}
		if p.Order != nil {
			if err := setOrder(tx, t, s, *p.Order); err != nil {
				return err
			}
			if err := event("sub.ordered", map[string]any{"order": *p.Order}); err != nil {
				return err
			}
		}
		out, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

// checkOf is what to check after the release: a config template and/or custom text over it.
func (a *App) checkOf(s store.Subtask, spec CheckSpec) (text, template string, err error) {
	text, template = s.CheckText, s.CheckTemplate
	if spec.Template != "" {
		c, ok := a.cfg.Checks[spec.Template]
		if !ok {
			return "", "", usage("no check %q in the config", spec.Template)
		}
		text, template = strings.TrimSpace(c.Text), spec.Template
	}
	if spec.Text != nil {
		text = strings.TrimSpace(*spec.Text)
		if spec.Template == "" {
			template = ""
		}
	}
	return text, template, nil
}

// setOrder puts the subtask at place n of the execution order (the number on the card), shifting the rest.
func setOrder(tx *store.Tx, t store.Task, s store.Subtask, n int) error {
	subs, err := tx.Subs(t.ID)
	if err != nil {
		return err
	}
	if n < 1 || n > len(subs) {
		return usage("place must be from 1 to %d", len(subs))
	}
	rest := slices.DeleteFunc(slices.Clone(subs), func(x store.Subtask) bool { return x.ID == s.ID })
	for i, x := range slices.Insert(rest, n-1, s) {
		if err := tx.SetSubRank(x.ID, float64(i+1)); err != nil {
			return err
		}
	}
	return nil
}
