package app

import (
	"encoding/json"
	"fmt"
	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/store"
	"regexp"
)

type App struct {
	cfg     config.Config
	store   *store.Store
	Actor   string
	Runtime *Runtime
	// trustFolder marks a folder as trusted for Claude; tests write to a temporary .claude.json.
	trustFolder func(folder string) error
	// claudeTrusts — Claude already trusts a folder or its parent; tests read a temporary .claude.json.
	claudeTrusts func(folder string) bool
}

func New(cfg config.Config, st *store.Store, actor string) *App {
	if actor == "" {
		actor = "me"
	}
	return &App{cfg: cfg, store: st, Actor: actor, trustFolder: agents.TrustClaudeFolder, claudeTrusts: agents.ClaudeTrusts}
}

// maxSuffix bounds the subtask suffix: it is part of branch and workspace names.
const maxSuffix = 24

var (
	// ticketRe — tracker keys: PROJ-123 (Jira, Linear, YouTrack), #123 and repo#123 (GitHub and GitLab issues).
	ticketRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*-[0-9]+|([A-Za-z0-9_.-]+)?#[0-9]+)$`)
	suffixRe = regexp.MustCompile(fmt.Sprintf(`^[a-z0-9][a-z0-9-]{0,%d}$`, maxSuffix-1))
)

type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

func usage(format string, args ...any) error { return &UsageError{i18n.T(format, args...)} }

func payload(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
