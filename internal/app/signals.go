package app

import (
	"cmp"
	"context"
	"slices"

	"go.asvdev.tech/herdr-tq/internal/facts"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

type SignalFact = facts.SignalFact

// ApplySignals moves on subtasks whose awaited event happened; a failed one calls me, or with wake the agent.
// A signal the subtask does not wait for now is skipped: an adapter may report everything it knows.
func (a *App) ApplySignals(ctx context.Context, taskID int64, fs []SignalFact) error {
	var live map[string]bool
	if slices.ContainsFunc(fs, func(f SignalFact) bool { return f.Failed }) {
		var err error
		if live, err = a.liveAuthors(ctx, taskID); err != nil {
			return err
		}
	}
	var wakes []wake
	var moves []moved
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByID(taskID)
		if err != nil {
			return err
		}
		for _, f := range fs {
			s, err := tx.SubBySuffix(t.ID, f.Sub)
			if err != nil {
				return err
			}
			if !a.awaits(s, f.Name) {
				continue
			}
			if f.Failed {
				w, err := a.signalFailed(tx, t, s, f, live)
				if err != nil {
					return err
				}
				if !w.empty() {
					wakes = append(wakes, w)
				}
				continue
			}
			if _, err := tx.CloseRequests(t.ID, &s.ID, model.ReqSignalFailed); err != nil {
				return err
			}
			if next, ok := a.cfg.Routes[s.Route].Next(s.Stage, s.Skipped); ok {
				if _, err := a.moveTx(tx, t, s, next.Name, model.Waits[model.UntilSignal].MovedText(cmp.Or(f.Text, f.Name))); err != nil {
					return err
				}
				moves = append(moves, moved{t.Key(), s.Suffix, next.Name})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.autostartAll(ctx, moves)
	return a.deliver(ctx, wakes)
}

func (a *App) awaits(s store.Subtask, signal string) bool {
	st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
	return s.Status == model.SubActive && st.Until == model.UntilSignal && st.Signal == signal
}

// signalFailed: once per failure text, as the adapter repeats it every pass.
func (a *App) signalFailed(tx *store.Tx, t store.Task, s store.Subtask, f SignalFact, live map[string]bool) (wake, error) {
	text := i18n.T("Event %s went wrong: %s", f.Name, cmp.Or(f.Text, i18n.T("the adapter gave no reason")))
	if f.URL != "" {
		text += "\n- " + f.URL
	}
	created, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqSignalFailed, text, "signal:"+f.Name+":"+f.Text)
	if err != nil || !created {
		return wake{}, err
	}
	if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "signal.failed", payload(map[string]any{"signal": f.Name, "text": f.Text, "url": f.URL})); err != nil {
		return wake{}, err
	}
	return a.wakeAuthor(tx, t, s, live, model.ReqSignalFailed, text, nil)
}

// Signal is tq signal: the event for one subtask, by hand or from a script. Unlike an adapter fact, a signal
// the subtask does not wait for is an error: the caller should know it changed nothing.
func (a *App) Signal(ctx context.Context, taskRef, suffix string, f SignalFact) (TaskView, error) {
	var t store.Task
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		var s store.Subtask
		var err error
		if t, s, err = a.taskSub(tx, taskRef, suffix); err != nil {
			return err
		}
		if !a.awaits(s, f.Name) {
			return usage("%s/%s is at stage %s and does not wait for signal %s", t.Key(), s.Suffix, s.Stage, f.Name)
		}
		return nil
	}); err != nil {
		return TaskView{}, err
	}
	f.Sub = suffix
	if err := a.ApplySignals(ctx, t.ID, []SignalFact{f}); err != nil {
		return TaskView{}, err
	}
	return a.Show(ctx, t.Key())
}
