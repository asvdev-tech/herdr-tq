package app

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// setFinal marks the subtask that sums the task up; nothing may wait for it, as it waits for everyone.
func (a *App) setFinal(tx *store.Tx, t store.Task, s store.Subtask, final bool) error {
	if s.Final == final {
		return nil
	}
	if final {
		subs, err := tx.Subs(t.ID)
		if err != nil {
			return err
		}
		for _, o := range subs {
			if o.Final && o.ID != s.ID {
				return usage("task %s already has a final subtask: %s", t.Key(), o.Suffix)
			}
		}
		rows, err := tx.TaskDeps(t.ID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.DependsOn == s.ID {
				return usage("another subtask waits for %s, so it cannot be the final one: tq sub update --drop-after %s", s.Suffix, s.Suffix)
			}
		}
	}
	if err := tx.SetSubFinal(s.ID, final); err != nil {
		return err
	}
	return tx.AddEvent(t.ID, &s.ID, a.Actor, "sub.final", payload(map[string]any{"final": final}))
}

// finalDeps: the final subtask waits for every other one up to the pipeline's stage, unless its own after
// already names that one.
func (a *App) finalDeps(tx *store.Tx, s store.Subtask, siblings map[int64]store.Subtask, deps []model.Dep) ([]model.Dep, error) {
	until := ""
	switch pl, err := tx.PipelineOf(s.TaskID); {
	case err == nil:
		until = pl.Until
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	var others []store.Subtask
	for _, o := range siblings {
		named := slices.ContainsFunc(deps, func(d model.Dep) bool { return d.On == o.Suffix })
		if o.ID != s.ID && !o.Final && o.Status != model.SubCancelled && !named {
			others = append(others, o)
		}
	}
	slices.SortFunc(others, func(x, y store.Subtask) int { return cmp.Compare(x.Rank, y.Rank) })
	for _, o := range others {
		r := a.cfg.Routes[o.Route]
		u := until
		if r.Index(u) < 0 {
			u = r[len(r)-1].Name
		}
		deps = append(deps, model.Dep{On: o.Suffix, Until: u, OnRoute: r, OnStage: o.Stage, OnStatus: o.Status, Auto: true})
	}
	return deps, nil
}

// subResults lists the subtasks other than skip: stage, the last stage result, PRs.
func (a *App) subResults(tx *store.Tx, v TaskView, subs []store.Subtask, skip int64) (string, error) {
	var b strings.Builder
	for _, s := range subs {
		if s.ID == skip || s.Status == model.SubCancelled {
			continue
		}
		runs, err := tx.SubRuns(s.ID)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "- `%s` %s — %s", s.Suffix, s.Title, s.Stage)
		for i := len(runs) - 1; i >= 0; i-- {
			if runs[i].Status == model.RunSucceeded && runs[i].Summary != "" {
				b.WriteString(": " + runs[i].Summary)
				break
			}
		}
		if sv := subView(&v, s.Suffix); sv != nil {
			for _, p := range sv.PRs {
				b.WriteString("; " + p.URL)
			}
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}
