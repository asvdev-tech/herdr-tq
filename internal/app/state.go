package app

import (
	"fmt"
	"slices"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// SubState is what to show about a subtask: a short text and a tone (its color on the board).
type SubState struct {
	Text string `json:"text"`
	Tone string `json:"tone"` // done | idle | blocked | working | unknown | stale, or a request tone: broken | answer | ok
}

func subState(sv SubView, route model.Route) SubState {
	switch {
	case sv.Status == model.SubDone:
		return SubState{i18n.T("done"), "done"}
	case sv.Status == model.SubCancelled:
		return SubState{i18n.T("cancelled"), "idle"}
	case sv.NeedsMe:
		return SubState{model.LabelTitle("needs_me"), string(sv.Tone)}
	case sv.StartBlocked:
		var open []string
		for _, d := range sv.Deps {
			if !d.Satisfied {
				open = append(open, d.On)
			}
		}
		return SubState{i18n.T("starts after %s", strings.Join(open, ", ")), "unknown"}
	}
	st, _ := route.Stage(sv.Stage)
	switch st.Handler {
	case model.HandlerHuman:
		if route.Index(sv.Stage) == 0 {
			return SubState{i18n.T("not started"), "idle"}
		}
		return SubState{i18n.T("waiting for an answer"), "idle"}
	case model.HandlerAgent:
		switch {
		case sv.Phase == model.PhaseRunning && st.Observes():
			return SubState{i18n.T("agent is checking"), "working"}
		case sv.Phase == model.PhaseRunning:
			return SubState{i18n.T("agent is working"), "working"}
		case sv.Phase == model.PhaseFailed:
			return SubState{i18n.T("agent failed"), "blocked"}
		case sv.Phase == model.PhaseWaiting && st.StartAfter == model.StartAfterReleaseDeployed:
			return SubState{i18n.T("release in progress"), "working"}
		case st.Observes():
			return SubState{i18n.T("waiting for check"), "idle"}
		}
		return SubState{i18n.T("waiting for agent start"), "idle"}
	case model.HandlerWatch:
		if st.Until == model.UntilPRsMerged {
			for _, p := range sv.PRs {
				if p.State == "open" {
					return reviewState(sv, p)
				}
			}
			return SubState{i18n.T("no PR yet"), "unknown"}
		}
		if st.Until == model.UntilSignal {
			return SubState{i18n.T("waiting for %s", st.Signal), "idle"}
		}
		return SubState{model.Waits[st.Until].Title(), "idle"}
	}
	return SubState{sv.Stage, "idle"}
}

// reviewState: whose turn it is in the PR review — mine, the agent's or the reviewers'.
func reviewState(sv SubView, pr store.PR) SubState {
	n := fmt.Sprintf("PR #%d", pr.Number)
	asks := func(k model.RequestKind) bool { return slices.Contains(sv.Asks, k) }
	switch {
	case asks(model.ReqMergeReady):
		return SubState{n + " · " + i18n.T("ready to merge"), "blocked"}
	case pr.CI == "failed":
		return SubState{n + " · " + i18n.T("build failed"), "blocked"}
	case sv.Run != nil && sv.Run.Status == model.RunRunning && sv.Run.Stage == sv.Stage:
		return SubState{n + " · " + i18n.T("agent is fixing comments"), "working"}
	case asks(model.ReqAutoReview) || asks(model.ReqQuestion):
		return SubState{n + " · " + i18n.T("waiting for my decision"), "blocked"}
	case pr.OpenThreads > 0:
		return SubState{n + " · " + i18n.T("comments: %d", pr.OpenThreads), "working"}
	case pr.CI == "running":
		return SubState{n + " · " + i18n.T("CI running"), "working"}
	}
	return SubState{n + " · " + i18n.T("in review"), "working"}
}
