// Package agents starts stage agents in Herdr app and learns their state through herdr-core (hc).
package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/xexec"
)

type Spec struct {
	Name       string // space name or terminal label
	Space      string // space to add the tab to; empty or missing — a new one
	Tab        string
	Folder     string
	Argv       []string
	Task       string // the first message to the agent
	Background bool   // no tab: post-release checks
	Session    string // the Claude session in Argv: a failed step may still have started it
}

type Handle struct {
	Terminal string
	Space    string
}

// Agent states as hc reports them; empty — the agent has not settled yet.
const (
	Working = "working"
	Blocked = "blocked"
	Idle    = "idle"
	Done    = "done"
)

type State struct {
	Live  bool
	State string
	Kind  string // for blocked: permission, question…
	Msg   string
	Since time.Time // when the agent entered this state
	Space string    // Herdr app space of the tab; empty — a background terminal
}

type Executor interface {
	Start(ctx context.Context, s Spec) (Handle, error)
	Send(ctx context.Context, terminal, text string) error
	State(ctx context.Context, terminal string) (State, error)
	Close(ctx context.Context, terminal string) error
	// CloseSpace closes the terminal's space with all its tabs.
	CloseSpace(ctx context.Context, terminal string) error
	// Agents: live agent terminals by working dir, including ones not opened by tq.
	Agents(ctx context.Context) (map[string][]string, error)
	// FindSession: the live terminal running the Claude session, if any.
	FindSession(ctx context.Context, session string) (Handle, bool)
}

// Herdr starts agents in Herdr app tabs with the task as the first message. With the app window closed
// the agent starts in herdr-core and shows up in the app later.
type Herdr struct{}

// A step that did not answer may still have opened its tab: a slow Herdr app answers late or times out. The
// next step would start the same session again, and Claude refuses a session id already in use.
func (hd Herdr) Start(ctx context.Context, s Spec) (Handle, error) {
	if !s.Background {
		argv, _ := json.Marshal(s.Argv)
		if s.Space != "" {
			out, err := run(ctx, "herdr-app", "do", "tab.new", "--space", s.Space, "--name", s.Tab, "--folder", s.Folder,
				"--argv", string(argv), "--task", s.Task, "--focus", "false")
			if h, ok := parseHandle(out, err); ok {
				h.Space = s.Space
				return h, nil
			}
			if h, ok := hd.awaitSession(ctx, s.Session); ok {
				return h, nil
			}
		}
		out, err := run(ctx, "herdr-app", "do", "space.new", "--name", s.Name, "--tab", s.Tab, "--folder", s.Folder,
			"--argv", string(argv), "--task", s.Task, "--focus", "false")
		if h, ok := parseHandle(out, err); ok {
			return h, nil
		}
		if h, ok := hd.awaitSession(ctx, s.Session); ok {
			return h, nil
		}
	}
	args := []string{"run", "--bg", "--json", "--no-parent", "--cwd", s.Folder, "--label", "tq=" + s.Name, "--"}
	args = append(args, s.Argv...)
	args = append(args, s.Task)
	out, err := run(ctx, "hc", args...)
	if err != nil {
		return Handle{}, err
	}
	var h struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal(out, &h); err != nil || h.Address == "" {
		return Handle{}, i18n.Errorf("hc run: unexpected response: %s", out)
	}
	return Handle{Terminal: h.Address}, nil
}

// awaitSession gives a tab that opened without an answer a few seconds to show up in hc.
func (hd Herdr) awaitSession(ctx context.Context, session string) (Handle, bool) {
	if session == "" {
		return Handle{}, false
	}
	for i := range sessionTries {
		if i > 0 {
			select {
			case <-ctx.Done():
				return Handle{}, false
			case <-time.After(time.Second):
			}
		}
		if found, ok := hd.FindSession(ctx, session); ok {
			return found, true
		}
	}
	return Handle{}, false
}

const sessionTries = 5

func (Herdr) FindSession(ctx context.Context, session string) (Handle, bool) {
	if session == "" {
		return Handle{}, false
	}
	terms, err := terminals(ctx)
	if err != nil {
		return Handle{}, false
	}
	// Not by agent: a tab that has just opened may not have it detected yet.
	for _, t := range terms {
		if t.State != "live" {
			continue
		}
		out, err := run(ctx, "hc", "get", t.Address, "--json")
		if err != nil {
			continue
		}
		if space, ok := runsSession(out, session); ok {
			return Handle{Terminal: t.Address, Space: space}, true
		}
	}
	return Handle{}, false
}

// runsSession: the foreground process runs the session (--session-id or --resume); its space. Not the
// terminal's argv: a tab wraps the agent in a shell that keeps those arguments after the agent exits.
func runsSession(get []byte, session string) (string, bool) {
	var g struct {
		Foreground struct{ Argv []string } `json:"foreground"`
		Labels     map[string]string       `json:"labels"`
	}
	if json.Unmarshal(get, &g) != nil {
		return "", false
	}
	argv := g.Foreground.Argv
	for i, a := range argv {
		if i > 0 && a == session && (argv[i-1] == "--session-id" || argv[i-1] == "--resume") {
			return g.Labels["herdr.space"], true
		}
	}
	return "", false
}

type lsTerminal struct{ Address, Agent, Cwd, State string }

func terminals(ctx context.Context) ([]lsTerminal, error) {
	out, err := run(ctx, "hc", "ls", "--json")
	if err != nil {
		return nil, err
	}
	var v struct {
		Terminals []lsTerminal `json:"terminals"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("hc ls: %w", err)
	}
	return v.Terminals, nil
}

func (Herdr) Agents(ctx context.Context) (map[string][]string, error) {
	terms, err := terminals(ctx)
	if err != nil {
		return nil, err
	}
	found := map[string][]string{}
	for _, t := range terms {
		if t.State != "live" || t.Agent == "" || shells[t.Agent] {
			continue
		}
		// cwd in hc ls is where the terminal opened; the agent may have started after cd, so take the process dir.
		dir := t.Cwd
		if out, err := run(ctx, "hc", "get", t.Address, "--json"); err == nil {
			var g struct {
				Foreground struct{ Cwd string } `json:"foreground"`
			}
			if json.Unmarshal(out, &g) == nil && g.Foreground.Cwd != "" {
				dir = g.Foreground.Cwd
			}
		}
		found[dir] = append(found[dir], t.Address)
	}
	return found, nil
}

func (Herdr) Send(ctx context.Context, terminal, text string) error {
	_, err := run(ctx, "hc", "send", terminal, text)
	return err
}

func (Herdr) State(ctx context.Context, terminal string) (State, error) {
	out, err := run(ctx, "hc", "get", terminal, "--json")
	if err != nil {
		return State{}, err
	}
	return parseState(out)
}

func parseState(out []byte) (State, error) {
	var g struct {
		State      string `json:"state"`
		Turn       int    `json:"turn"`
		Foreground struct {
			Name string `json:"name"`
		} `json:"foreground"`
		StatusMS int64             `json:"status_ms"`
		Labels   map[string]string `json:"labels"`
		Status   *struct {
			State string `json:"state"`
			Kind  string `json:"kind"`
			Msg   string `json:"msg"`
		} `json:"status"`
	}
	if err := json.Unmarshal(out, &g); err != nil {
		return State{}, fmt.Errorf("hc get: %w", err)
	}
	// The agent has answered and the shell is in the foreground again: the agent exited, the tab stayed.
	exited := g.Turn > 0 && shells[g.Foreground.Name]
	st := State{Live: g.State == "live" && !exited, Space: g.Labels["herdr.space"]}
	if g.StatusMS > 0 {
		st.Since = time.UnixMilli(g.StatusMS)
	}
	if g.Status != nil {
		st.State, st.Kind, st.Msg = g.Status.State, g.Status.Kind, g.Status.Msg
	}
	return st, nil
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return xexec.Run(ctx, "", name, args...)
}

// Uses reports whether argv runs agent name (claude, codex), also via a wrapper like `<wrapper> claude`.
func Uses(argv []string, name string) bool {
	for _, a := range argv {
		if a == name || strings.HasSuffix(a, "/"+name) {
			return true
		}
	}
	return false
}

var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true}

func parseHandle(out []byte, err error) (Handle, bool) {
	var h Handle
	if err != nil || json.Unmarshal(out, &h) != nil || h.Terminal == "" {
		return Handle{}, false
	}
	return h, true
}

// Close closes the agent's tab in Herdr app; without a tab (background) it kills the terminal.
func (Herdr) Close(ctx context.Context, terminal string) error {
	labels, err := herdrLabels(ctx, terminal)
	if err != nil {
		return err
	}
	if tab := labels["herdr.tab"]; tab != "" {
		_, err = run(ctx, "herdr-app", "do", "tab.close", "--id", tab, "--confirmed", "true")
		return err
	}
	_, err = run(ctx, "hc", "kill", terminal)
	return err
}

// CloseSpace is for an agent in its own space: an empty space is useless after the tab.
func (h Herdr) CloseSpace(ctx context.Context, terminal string) error {
	labels, err := herdrLabels(ctx, terminal)
	if err != nil {
		return err
	}
	if space := labels["herdr.space"]; space != "" {
		_, err = run(ctx, "herdr-app", "do", "space.close", "--id", space, "--confirmed", "true")
		return err
	}
	return h.Close(ctx, terminal)
}

func herdrLabels(ctx context.Context, terminal string) (map[string]string, error) {
	out, err := run(ctx, "hc", "get", terminal, "--json")
	if err != nil {
		return nil, err
	}
	var g struct {
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(out, &g); err != nil {
		return nil, fmt.Errorf("hc get: %w", err)
	}
	return g.Labels, nil
}
