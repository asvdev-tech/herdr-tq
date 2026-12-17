package model

import (
	"encoding/json"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// AgentRef is an agent in the config: a name from [agents] ("codex") or a whole command (["claude"]).
type AgentRef struct {
	Name string
	Argv []string
}

func (r AgentRef) IsZero() bool { return r.Name == "" && len(r.Argv) == 0 }

func (r *AgentRef) UnmarshalTOML(v any) error {
	switch v := v.(type) {
	case string:
		r.Name = v
	case []any:
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return i18n.Errorf("agent: expected strings in the command, not %T", x)
			}
			r.Argv = append(r.Argv, s)
		}
	default:
		return i18n.Errorf("agent: expected a name from [agents] or a command as a list, not %T", v)
	}
	return nil
}

func (r AgentRef) MarshalJSON() ([]byte, error) {
	if r.Name != "" {
		return json.Marshal(r.Name)
	}
	return json.Marshal(r.Argv)
}
