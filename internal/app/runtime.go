package app

import (
	"context"
	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// Runtime is what launching agents needs; set by the CLI, replaced in tests.
type Runtime struct {
	Exec agents.Executor
	Git  agents.Git // nil — the git binary
	// Ticket* talk to the task tracker (the tracker adapter); nil — no tracker.
	TicketIssue  func(ctx context.Context, key string) (summary, description string, err error)
	TicketMove   func(ctx context.Context, key, transition, resolution string) (moved bool, err error)
	TicketStatus func(ctx context.Context, key string) (string, error)
	RunsDir      string
	StartEditor  func(argv []string) error
	// CIDigest summarizes a failed CI build for the agent: the step and the log lines before the error.
	CIDigest func(ctx context.Context, buildURL string) (string, error)
	FindApp  func(bundle string) (string, error)
}

type noRuntimeError struct{}

func (noRuntimeError) Error() string { return i18n.T("agent launching is not configured") }

var errNoRuntime error = noRuntimeError{}

func (a *App) git() agents.Git {
	if a.Runtime != nil && a.Runtime.Git != nil {
		return a.Runtime.Git
	}
	return agents.GitCLI{}
}

// as is the same app recording actions on behalf of actor.
func (a *App) as(actor string) *App {
	b := *a
	b.Actor = actor
	return &b
}
