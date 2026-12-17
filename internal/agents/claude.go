package agents

import (
	"strings"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// Name labels the agent: Claude, Codex or the command itself.
func Name(argv []string) string {
	switch {
	case Uses(argv, "codex"):
		return "Codex"
	case IsClaude(argv):
		return "Claude"
	case len(argv) == 0:
		return i18n.T("profile agent")
	}
	return strings.Join(argv, " ")
}

func IsClaude(argv []string) bool { return Uses(argv, "claude") }

// ClaudeArgs adds flags for Claude itself; behind a wrapper they are separated from the wrapper's flags by "--".
func ClaudeArgs(argv []string, extra ...string) []string {
	out := append([]string{}, argv...)
	wrapped := len(out) > 0 && !strings.HasSuffix(out[0], "claude")
	hasSep := false
	for _, a := range out {
		hasSep = hasSep || a == "--"
	}
	if wrapped && !hasSep {
		out = append(out, "--")
	}
	return append(out, extra...)
}
