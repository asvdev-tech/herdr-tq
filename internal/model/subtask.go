package model

import (
	"fmt"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

type Phase string

const (
	PhaseIdle    Phase = "idle"
	PhaseReady   Phase = "ready"
	PhaseRunning Phase = "running"
	PhaseWaiting Phase = "waiting"
	PhaseFailed  Phase = "failed"
)

type SubStatus string

const (
	SubActive    SubStatus = "active"
	SubDone      SubStatus = "done"
	SubCancelled SubStatus = "cancelled"
)

// EntryPhase: an agent with start_after waits for an event (e.g. a release rollout), other agents for a start.
func EntryPhase(st Stage) Phase {
	switch st.Handler {
	case HandlerAgent:
		if st.StartAfter != "" {
			return PhaseWaiting
		}
		return PhaseReady
	case HandlerWatch:
		return PhaseWaiting
	default:
		return PhaseIdle
	}
}

type Sub struct {
	Stage        string
	Phase        Phase
	Status       SubStatus
	HasCheck     bool
	HasPR        bool
	HasActiveRun bool
}

// Dep is a dependency on another subtask of the same task.
type Dep struct {
	Auto     bool // the final subtask's, not set by after
	On       string
	Until    string
	OnRoute  Route
	OnStage  string
	OnStatus SubStatus
}

func (d Dep) Satisfied() bool {
	switch d.OnStatus {
	case SubDone, SubCancelled:
		return true
	}
	want := d.OnRoute.Index(d.Until)
	if want < 0 {
		return false
	}
	return d.OnRoute.Index(d.OnStage) >= want
}

func (d Dep) String() string { return i18n.T("%s until %s", d.On, d.Until) }

type Effect string

const (
	EffectStopRun    Effect = "stop_run"
	EffectStartAgent Effect = "start_agent"
)

type Violation struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Items   []string `json:"items,omitempty"` // what it is about: awaited subtasks or what is left
}

type MoveResult struct {
	Stage      string
	Phase      Phase
	Status     SubStatus
	Violations []Violation
	Effects    []Effect
}

// msgError is a sentinel error whose English text is translated when shown.
type msgError string

func (e msgError) Error() string { return i18n.T(string(e)) }

var (
	ErrUnknownStage = msgError("no such stage in the route")
	ErrSameStage    = msgError("the subtask is already in this stage")
	ErrCancelled    = msgError("the subtask is cancelled")
)

type NeedsReasonError struct{ Violations []Violation }

func (e *NeedsReasonError) Error() string {
	msgs := make([]string, len(e.Violations))
	for i, v := range e.Violations {
		msgs[i] = v.Message
	}
	return i18n.T("reason required: %s", strings.Join(msgs, "; "))
}

// PlanMove checks a manual move. Rule violations are let through only with a reason.
func PlanMove(route Route, sub Sub, deps []Dep, target, reason string) (MoveResult, error) {
	if sub.Status == SubCancelled {
		return MoveResult{}, ErrCancelled
	}
	to, ok := route.Stage(target)
	if !ok {
		return MoveResult{}, fmt.Errorf("%w: %s", ErrUnknownStage, target)
	}
	if target == sub.Stage {
		return MoveResult{}, ErrSameStage
	}

	from := route.Index(sub.Stage)
	forward := route.Index(target) > from

	var violations []Violation
	if forward && from == 0 {
		var open []string
		for _, d := range deps {
			if !d.Satisfied() {
				open = append(open, d.String())
			}
		}
		if len(open) > 0 {
			violations = append(violations, Violation{"dep", i18n.T("waiting for subtasks: %s", strings.Join(open, ", ")), open})
		}
	}
	if forward && to.Until == UntilPRsMerged && !sub.HasPR {
		violations = append(violations, Violation{Code: "pr", Message: i18n.T("no PR is linked to the subtask — the stage has nothing to wait for")})
	}
	if to.Requires == RequiresCheck && !sub.HasCheck {
		violations = append(violations, Violation{Code: "check", Message: i18n.T("what to check after the release is not set")})
	}
	if len(violations) > 0 && strings.TrimSpace(reason) == "" {
		return MoveResult{}, &NeedsReasonError{violations}
	}

	res := MoveResult{Stage: target, Phase: EntryPhase(to), Status: SubActive, Violations: violations}
	if to.Handler == HandlerTerminal {
		res.Status = SubDone
	}
	if sub.HasActiveRun {
		res.Effects = append(res.Effects, EffectStopRun)
	}
	if to.Handler == HandlerAgent && to.StartAfter == "" {
		res.Effects = append(res.Effects, EffectStartAgent)
	}
	return res, nil
}

// StartsTask: the move takes the subtask out of the first stage, so work on the task has begun.
func StartsTask(route Route, from, to string) bool {
	return route.Index(from) == 0 && route.Index(to) > 0
}
