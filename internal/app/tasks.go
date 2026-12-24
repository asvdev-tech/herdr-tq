package app

import (
	"context"
	"errors"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
	"slices"
	"strings"
	"time"
)

type Created struct {
	Task    TaskView `json:"task"`
	Created bool     `json:"created"`
}

// NewTask never creates twice: the same ticket or an open task without one and with the same title is returned.
func (a *App) NewTask(ctx context.Context, title, ticket, profile string) (Created, error) {
	title = strings.TrimSpace(title)
	ticket = normTicket(ticket)
	if title == "" && ticket == "" {
		return Created{}, usage("title or ticket key required")
	}
	if ticket != "" && !ticketRe.MatchString(ticket) {
		return Created{}, usage("ticket key %q does not look like PROJ-123, #123 or repo#123", ticket)
	}
	if title == "" && a.Runtime != nil && a.Runtime.TicketIssue != nil {
		if summary, _, err := a.Runtime.TicketIssue(ctx, ticket); err == nil {
			title = summary // if the tracker is unavailable, the key stands in for the title
		}
	}
	if title == "" {
		title = ticket
	}
	if profile == "" {
		profile = a.cfg.DefaultProfile
	}
	if _, ok := a.cfg.Profiles[profile]; !ok {
		return Created{}, usage("no profile %q in the config", profile)
	}
	var out Created
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		var existing store.Task
		var err error
		if ticket != "" {
			existing, err = tx.TaskByTicket(ticket)
		} else {
			existing, err = tx.ActiveTaskByTitle(title)
		}
		if err == nil {
			out.Task, err = a.taskView(tx, existing)
			return err
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		t, err := tx.InsertTask(title, ticket, profile)
		if err != nil {
			return err
		}
		if err := tx.AddEvent(t.ID, nil, a.Actor, "task.created", payload(map[string]any{"title": title, "ticket": ticket})); err != nil {
			return err
		}
		out.Created = true
		out.Task, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

func (a *App) mutateTask(ctx context.Context, taskRef string, fn func(tx *store.Tx, t *store.Task, v TaskView) (string, map[string]any, error)) (TaskView, error) {
	var out TaskView
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		before, err := a.taskView(tx, t)
		if err != nil {
			return err
		}
		typ, data, err := fn(tx, &t, before)
		if err != nil {
			return err
		}
		if typ != "" {
			if err := tx.UpdateTask(t); err != nil {
				return err
			}
			if err := tx.AddEvent(t.ID, nil, a.Actor, typ, payload(data)); err != nil {
				return err
			}
		}
		out, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

func (a *App) StartTask(ctx context.Context, taskRef string) (TaskView, error) {
	v, err := a.mutateTask(ctx, taskRef, func(_ *store.Tx, t *store.Task, _ TaskView) (string, map[string]any, error) {
		switch t.Status {
		case model.TaskInProgress:
			return "", nil, nil
		case model.TaskDone:
			return "", nil, usage("task %s is closed; run tq reopen first", t.Key())
		}
		t.Status = model.TaskInProgress
		return "task.started", map[string]any{}, nil
	})
	if err != nil {
		return v, err
	}
	return a.syncTicket(ctx, v, ticketStart)
}

func (a *App) PauseTask(ctx context.Context, taskRef string, until time.Time, reason string) (TaskView, error) {
	if !until.After(a.store.Now()) {
		return TaskView{}, usage("pause end must be in the future")
	}
	return a.mutateTask(ctx, taskRef, func(_ *store.Tx, t *store.Task, _ TaskView) (string, map[string]any, error) {
		if t.Status == model.TaskDone {
			return "", nil, usage("task %s is closed", t.Key())
		}
		t.PausedUntil, t.PauseReason = &until, reason
		return "task.paused", map[string]any{"until": until, "reason": reason}, nil
	})
}

func (a *App) UnpauseTask(ctx context.Context, taskRef string) (TaskView, error) {
	return a.mutateTask(ctx, taskRef, func(_ *store.Tx, t *store.Task, _ TaskView) (string, map[string]any, error) {
		if t.PausedUntil == nil {
			return "", nil, nil
		}
		t.PausedUntil, t.PauseReason = nil, ""
		return "task.unpaused", map[string]any{}, nil
	})
}

// RenameTask fixes the title. It must not match another open task without a ticket: tq new finds an
// existing task by title.
func (a *App) RenameTask(ctx context.Context, taskRef, title string) (TaskView, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return TaskView{}, usage("task title required")
	}
	return a.mutateTask(ctx, taskRef, func(tx *store.Tx, t *store.Task, _ TaskView) (string, map[string]any, error) {
		if t.Title == title {
			return "", nil, nil
		}
		switch other, err := tx.ActiveTaskByTitle(title); {
		case err == nil && other.ID != t.ID:
			return "", nil, usage("title \"%s\" is already taken by %s", title, other.Key())
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return "", nil, err
		}
		old := t.Title
		t.Title = title
		return "task.renamed", map[string]any{"from": old, "title": title}, nil
	})
}

func (a *App) CloseTask(ctx context.Context, taskRef, reason string) (TaskView, error) {
	v, err := a.mutateTask(ctx, taskRef, func(_ *store.Tx, t *store.Task, v TaskView) (string, map[string]any, error) {
		if err := model.CheckClose(t.Status, v.Labels, reason); err != nil {
			return "", nil, err
		}
		t.Status, t.PausedUntil, t.PauseReason = model.TaskDone, nil, ""
		return "task.closed", map[string]any{"reason": reason, "remaining": v.Labels.Remaining}, nil
	})
	if err != nil {
		return v, err
	}
	return a.syncTicket(ctx, v, ticketClose)
}

func (a *App) ReopenTask(ctx context.Context, taskRef string) (TaskView, error) {
	return a.mutateTask(ctx, taskRef, func(_ *store.Tx, t *store.Task, _ TaskView) (string, map[string]any, error) {
		if t.Status != model.TaskDone {
			return "", nil, nil
		}
		t.Status = model.TaskInProgress
		return "task.reopened", map[string]any{}, nil
	})
}

func (a *App) checklistItem(tx *store.Tx, t store.Task, n int) (store.ChecklistItem, error) {
	items, err := tx.Checklist(t.ID)
	if err != nil {
		return store.ChecklistItem{}, err
	}
	if n < 1 || n > len(items) {
		return store.ChecklistItem{}, usage("%s has no item %d", t.Key(), n)
	}
	return items[n-1], nil
}

func (a *App) CheckAdd(ctx context.Context, taskRef, text string) (TaskView, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return TaskView{}, usage("empty item")
	}
	return a.mutateTask(ctx, taskRef, func(tx *store.Tx, t *store.Task, v TaskView) (string, map[string]any, error) {
		if slices.ContainsFunc(v.Checklist, func(c CheckView) bool { return c.Text == text }) {
			return "", nil, nil
		}
		return "check.added", map[string]any{"text": text}, tx.AddChecklist(t.ID, text)
	})
}

func (a *App) CheckSet(ctx context.Context, taskRef string, n int, done bool) (TaskView, error) {
	return a.mutateTask(ctx, taskRef, func(tx *store.Tx, t *store.Task, _ TaskView) (string, map[string]any, error) {
		item, err := a.checklistItem(tx, *t, n)
		if err != nil {
			return "", nil, err
		}
		if item.PromotedTo != "" {
			return "", nil, usage("item %d is already subtask %s", n, item.PromotedTo)
		}
		if item.Done == done {
			return "", nil, nil
		}
		return "check.set", map[string]any{"text": item.Text, "done": done}, tx.SetChecklistDone(item.ID, done)
	})
}

// CheckPromote turns a checklist item into a subtask; the item text becomes its title.
func (a *App) CheckPromote(ctx context.Context, taskRef string, n int, suffix, route, repo string) (SubCreated, error) {
	var out SubCreated
	repo, err := optRepoPath(repo)
	if err != nil {
		return out, err
	}
	err = a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		item, err := a.checklistItem(tx, t, n)
		if err != nil {
			return err
		}
		if item.PromotedTo != "" {
			return usage("item %d is already subtask %s", n, item.PromotedTo)
		}
		sub, created, err := a.addSubTx(tx, t, SubSpec{Suffix: suffix, Title: item.Text, Route: route, Repo: repo})
		if err != nil {
			return err
		}
		if err := tx.PromoteChecklist(item.ID, sub.ID); err != nil {
			return err
		}
		if err := tx.AddEvent(t.ID, &sub.ID, a.Actor, "check.promoted", payload(map[string]any{"text": item.Text})); err != nil {
			return err
		}
		out.Suffix, out.Created = sub.Suffix, created
		out.Task, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

// Resolve closes an inbox request: either "handled" or an answer.
func (a *App) Resolve(ctx context.Context, id int64, answer string) (TaskView, error) {
	var out TaskView
	deliverTo, decision := "", false
	var decided *moved
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		r, err := tx.RequestByID(id)
		if err != nil {
			return err
		}
		t, err := tx.TaskByID(r.TaskID)
		if err != nil {
			return err
		}
		if r.Status == "open" {
			if err := tx.AnswerRequest(id, answer); err != nil {
				return err
			}
			if err := tx.AddEvent(t.ID, r.SubID, a.Actor, "request.answered", payload(map[string]any{"id": id, "answer": answer})); err != nil {
				return err
			}
			// An agent's question: the answer goes to its terminal if the run is still going.
			if r.Kind == model.ReqQuestion && r.RunID != nil {
				if run, err := tx.RunByID(*r.RunID); err == nil && run.Status == model.RunRunning && run.Terminal != "" {
					deliverTo = run.Terminal
				}
			}
			// After the round limit my answer is what the agent does next: its stage starts with it.
			// A request from before tq returned the subtask to the fixing stage has no run: it starts nothing.
			if r.Kind == model.ReqRounds && r.SubID != nil && r.RunID != nil && strings.TrimSpace(answer) != "" {
				s, err := tx.SubByID(*r.SubID)
				if err != nil {
					return err
				}
				run, err := tx.RunByID(*r.RunID)
				if err != nil {
					return err
				}
				if st, _ := a.cfg.Routes[s.Route].Stage(s.Stage); s.Status == model.SubActive && st.Handler == model.HandlerAgent && s.Stage != run.Stage {
					switch active, err := tx.ActiveRun(s.ID); {
					case err == nil: // I told the agent in its tab too and the watcher took the session: it gets the decision
						deliverTo, decision = active.Terminal, true
					case errors.Is(err, store.ErrNotFound):
						decided = &moved{t.Key(), s.Suffix, s.Stage}
					default:
						return err
					}
				}
			}
			// "Check it yourself" and "look at the result": my answer is the acceptance, so the subtask moves on.
			if (r.Kind == model.ReqCheckMe || r.Kind == model.ReqResult) && r.SubID != nil {
				s, err := tx.SubByID(*r.SubID)
				if err != nil {
					return err
				}
				if next, ok := a.cfg.Routes[s.Route].Next(s.Stage, s.Skipped); ok && s.Status == model.SubActive {
					if _, err := a.moveTx(tx, t, s, next.Name, map[model.RequestKind]string{model.ReqCheckMe: i18n.T("checked it myself"), model.ReqResult: i18n.T("result accepted")}[r.Kind]); err != nil {
						return err
					}
				}
			}
		}
		out, err = a.taskView(tx, t)
		return err
	})
	if err == nil && decided != nil {
		var started RunStarted
		if started, err = a.startAgent(ctx, decided.task, decided.suffix, startContinue, strings.TrimSpace(answer)); err == nil {
			out = started.Task
		}
		return out, err
	}
	if err == nil && deliverTo != "" && a.Runtime != nil && a.Runtime.Exec != nil {
		text := answer
		if text == "" {
			text = i18n.T("ok")
		}
		if decision {
			text = i18n.T("The human's decision: %s", text)
		} else {
			text = i18n.T("The human's answer to your question: %s", text)
		}
		err = a.Runtime.Exec.Send(ctx, deliverTo, text)
	}
	return out, err
}

// normTicket — keys like PROJ-123 are upper-case in every tracker; #123 and repo#123 keep the case of the repo.
func normTicket(key string) string {
	key = strings.TrimSpace(key)
	if !strings.Contains(key, "#") {
		key = strings.ToUpper(key)
	}
	return key
}
