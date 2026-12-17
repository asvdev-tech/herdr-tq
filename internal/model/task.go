package model

import (
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

type TaskStatus string

const (
	TaskBacklog    TaskStatus = "backlog"
	TaskInProgress TaskStatus = "in_progress"
	TaskDone       TaskStatus = "done"
)

type TaskState struct {
	Status       TaskStatus
	PausedUntil  *time.Time
	LastActivity time.Time
}

type SubSummary struct {
	Suffix string
	Stage  string
	Status SubStatus
}

type ChecklistItem struct {
	Text       string
	Done       bool
	PromotedTo string
}

type OpenPR struct {
	Repo   string
	Number int
	Sub    string
}

// Title is the task status in words, the same in the CLI and on the board.
func (s TaskStatus) Title() string {
	switch s {
	case TaskBacklog:
		return i18n.T("backlog")
	case TaskInProgress:
		return i18n.T("in progress")
	case TaskDone:
		return i18n.T("closed")
	}
	return string(s)
}

// LabelTitles are English titles of task labels (keys are Labels JSON fields); show them via LabelTitle.
var LabelTitles = map[string]string{
	"needs_me": "needs me", "closable": "can be closed", "stale": "forgotten", "paused": "paused",
}

func LabelTitle(key string) string { return i18n.T(LabelTitles[key]) }

func TranslatedLabelTitles() map[string]string {
	out := make(map[string]string, len(LabelTitles))
	for k := range LabelTitles {
		out[k] = LabelTitle(k)
	}
	return out
}

type Labels struct {
	NeedsMe   bool     `json:"needs_me"`
	Stale     bool     `json:"stale"`
	Closable  bool     `json:"closable"`
	Paused    bool     `json:"paused"`
	Done      int      `json:"done"`
	Total     int      `json:"total"`
	Remaining []string `json:"remaining"`
}

type LabelInput struct {
	Task         TaskState
	Subs         []SubSummary
	Checklist    []ChecklistItem
	OpenPRs      []OpenPR
	OpenRequests int
}

func ComputeLabels(in LabelInput, now time.Time, staleAfter time.Duration) Labels {
	l := Labels{Remaining: []string{}}
	for _, s := range in.Subs {
		switch s.Status {
		case SubCancelled:
			continue
		case SubDone:
			l.Done++
		default:
			l.Remaining = append(l.Remaining, s.Suffix+": "+s.Stage)
		}
		l.Total++
	}
	items := 0
	for _, c := range in.Checklist {
		if c.PromotedTo != "" {
			continue
		}
		items++
		if !c.Done {
			l.Remaining = append(l.Remaining, i18n.T("item: %s", c.Text))
		}
	}
	for _, pr := range in.OpenPRs {
		where := i18n.T("not assigned")
		if pr.Sub != "" {
			where = pr.Sub
		}
		l.Remaining = append(l.Remaining, i18n.T("PR %s#%d is open (%s)", pr.Repo, pr.Number, where))
	}

	l.NeedsMe = in.OpenRequests > 0
	l.Paused = in.Task.PausedUntil != nil && in.Task.PausedUntil.After(now)
	hasWork := l.Total > 0 || items > 0
	l.Closable = in.Task.Status != TaskDone && hasWork && len(l.Remaining) == 0
	l.Stale = in.Task.Status == TaskInProgress && !l.Paused && now.Sub(in.Task.LastActivity) > staleAfter
	return l
}

var ErrAlreadyDone = msgError("the task is already closed")

// CheckClose: a closable task closes freely, otherwise only with a reason.
func CheckClose(status TaskStatus, l Labels, reason string) error {
	if status == TaskDone {
		return ErrAlreadyDone
	}
	if l.Closable || strings.TrimSpace(reason) != "" {
		return nil
	}
	why := []string{i18n.T("nothing to close: no subtasks or items")}
	if len(l.Remaining) > 0 {
		why = l.Remaining
	}
	return &NeedsReasonError{Violations: []Violation{{Code: "not_closable", Message: i18n.T("remaining: %s", strings.Join(why, "; ")), Items: why}}}
}
