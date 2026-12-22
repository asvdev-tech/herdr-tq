package app

import (
	"context"
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

type ticketEvent int

const (
	ticketStart ticketEvent = iota
	ticketClose
)

// syncTicket transitions the task's ticket as the profile says. A tracker error does not undo my action on
// the board: it becomes a "transition it yourself" request.
func (a *App) syncTicket(ctx context.Context, v TaskView, ev ticketEvent) (TaskView, error) {
	if v.Ticket == "" || a.Runtime == nil || a.Runtime.TicketMove == nil {
		return v, nil
	}
	p := a.cfg.Profiles[v.Profile]
	transition := p.TicketOnStart
	if ev == ticketClose {
		transition = p.TicketOnClose
	}
	if transition == "" {
		return v, nil
	}
	moved, moveErr := a.Runtime.TicketMove(ctx, v.Ticket, transition, p.TicketResolution)
	var out TaskView
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(v.Key)
		if err != nil {
			return err
		}
		if moveErr != nil {
			if _, err := tx.OpenRequestOnce(t.ID, nil, model.ReqTicket, i18n.T("Could not move %s to \"%s\": %v — move it in the tracker yourself", v.Ticket, transition, moveErr), "ticket:"+transition); err != nil {
				return err
			}
		} else {
			event := "ticket.moved"
			if !moved {
				event = "ticket.already" // the ticket was already in this status
			}
			if err := tx.AddEvent(t.ID, nil, a.Actor, event, payload(map[string]any{"transition": transition})); err != nil {
				return err
			}
		}
		out, err = a.taskView(tx, t)
		return err
	})
	return out, err
}

// RefreshTickets: the watcher stores ticket statuses of tasks in progress for the board to show.
func (a *App) RefreshTickets(ctx context.Context) []error {
	if a.Runtime == nil || a.Runtime.TicketStatus == nil {
		return nil
	}
	var tasks []store.Task
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		tasks, err = tx.Tasks(false)
		return err
	}); err != nil {
		return []error{err}
	}
	var errs []error
	for _, t := range tasks {
		if t.Ticket == "" {
			continue
		}
		status, err := a.Runtime.TicketStatus(ctx, t.Ticket)
		if err != nil {
			errs = append(errs, i18n.Errorf("%s: ticket status: %w", t.Ticket, err))
			continue
		}
		if status == t.TicketStatus {
			continue
		}
		if err := a.store.Write(ctx, func(tx *store.Tx) error { return tx.SetTicketStatus(t.ID, status) }); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// RemindRelease: a PR was merged long ago but the release has not started (releases are started by hand),
// or it started long ago but has not rolled out.
func (a *App) RemindRelease(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		return nil
	}
	now := a.store.Now()
	return a.store.Write(ctx, func(tx *store.Tx) error {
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
				st, ok := a.cfg.Routes[s.Route].Stage(s.Stage)
				if !ok || s.Status != model.SubActive || now.Sub(s.StageEnteredAt) < timeout {
					continue
				}
				wait := model.Waits[st.Until]
				text := ""
				switch {
				case wait.Late != "":
					text = wait.LateText(ago(now.Sub(s.StageEnteredAt)))
				case st.StartAfter == model.StartAfterReleaseDeployed && s.Phase == model.PhaseWaiting:
					// A rollout that failed unnoticed by the adapter would otherwise wait forever.
					text = i18n.T("the release started %s ago, but it has not rolled out — check the rollout", ago(now.Sub(s.StageEnteredAt)))
				default:
					continue
				}
				if _, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqReleaseLate, text, "late:"+s.StageEnteredAt.UTC().Format(time.RFC3339)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func ago(d time.Duration) string {
	if h := int(d.Hours()); h >= 24 {
		return i18n.T("%d d", h/24)
	} else if h > 0 {
		return i18n.T("%d h", h)
	}
	return i18n.T("%d min", int(d.Minutes()))
}
