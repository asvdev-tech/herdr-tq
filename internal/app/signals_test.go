package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func (h *harness) signals(key string, fs ...SignalFact) {
	h.Helper()
	must0(h.w.ApplySignals(h.ctx, h.taskID(key), fs))(h)
}

// The awaited event moves the subtask on; other events and other subtasks' stages are left alone.
func TestSignalMovesOn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-90", SubSpec{Route: "approval"})
	if s.view().Repo != "" {
		t.Fatal("a route waiting only for signals works without code")
	}
	s.move("Approval")
	if c := s.card(); c.State.Text != "waiting for legal_approved" || c.Signal != "legal_approved" || c.WithCode {
		t.Fatalf("the board names the event and shows no PR section: %q %q %v", c.State.Text, c.Signal, c.WithCode)
	}
	if !h.sub("PROJ-90", SubSpec{Suffix: "code", Route: "quick"}).card().WithCode {
		t.Fatal("a code route keeps the PR section")
	}
	h.signals("PROJ-90", SignalFact{Sub: "a", Name: "other_event", Done: true})
	if v := s.view(); v.Stage != "Approval" {
		t.Fatalf("an event the stage does not wait for changes nothing: %s", v.Stage)
	}
	h.signals("PROJ-90", SignalFact{Sub: "a", Name: "legal_approved", Done: true, Text: "approved by legal"})
	if v := s.view(); v.Stage != "Done" {
		t.Fatalf("the awaited event moves the subtask on: %s", v.Stage)
	}
}

// A failed event calls me once per failure; with wake the agent of that session gets it and my request closes.
func TestSignalFailed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-91", SubSpec{Route: "approval"})
	s.move("Approval")
	failed := SignalFact{Sub: "a", Name: "legal_approved", Failed: true, Text: "legal asks for a new clause", URL: "https://example.com/r/1"}
	h.signals("PROJ-91", failed)
	h.signals("PROJ-91", failed)
	if reqs := h.show("PROJ-91").Requests; len(reqs) != 1 || !strings.Contains(reqs[0].Text, "new clause") || !strings.Contains(reqs[0].Text, failed.URL) {
		t.Fatalf("one request with the reason and the link: %+v", reqs)
	}
	h.signals("PROJ-91", SignalFact{Sub: "a", Name: "legal_approved", Done: true})
	if reqs := h.requests("PROJ-91"); len(reqs) != 0 || s.view().Stage != "Done" {
		t.Fatalf("the event happened after all: the failure closes, the subtask moves on: %v %s", reqs, s.view().Stage)
	}

	w := h.sub("PROJ-92", SubSpec{Route: "approval"})
	w.move("Draft")
	draft := w.start()
	draft.report("success", "draft ready")
	h.signals("PROJ-92", failed)
	if msg := h.last(draft.Terminal); !strings.Contains(msg, "new clause") {
		t.Fatalf("wake: the Draft agent gets the failure: %q", msg)
	}
	if reqs := h.requests("PROJ-92"); slices.Contains(reqs, "signal_failed") {
		t.Fatalf("the agent took it, my request is closed: %v", reqs)
	}
}

// tq signal refuses an event the subtask does not wait for: the caller must know nothing changed.
func TestSignalCommand(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-93", SubSpec{Route: "approval"})
	var ue *UsageError
	if _, err := h.a.Signal(h.ctx, "PROJ-93", "a", SignalFact{Name: "legal_approved", Done: true}); !errors.As(err, &ue) {
		t.Fatalf("in Todo the subtask does not wait for the event: %v", err)
	}
	s.move("Approval")
	if v := must(h.a.Signal(h.ctx, "PROJ-93", "a", SignalFact{Name: "legal_approved", Done: true})); v(t).Subtasks[0].Stage != "Done" {
		t.Fatal("tq signal moves the subtask on")
	}
}

// The watcher moved the subtask to an agent stage: the agent starts like after a report. My own move does
// not start it, and a failed start is a request to me.
func TestWatcherMoveStartsAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-94", SubSpec{Route: "brief"})
	s.move("Answer")
	h.signals("PROJ-94", SignalFact{Sub: "a", Name: "answered", Done: true})
	if n, spec := h.started(); n != 1 || s.view().Stage != "Summary" || s.view().Phase != "running" {
		t.Fatalf("the Summary agent starts on the event: %d starts %+v, %s %s", n, spec, s.view().Stage, s.view().Phase)
	}

	m := h.sub("PROJ-95", SubSpec{Route: "brief"})
	m.move("Summary")
	if n, _ := h.started(); n != 1 || m.view().Phase != "ready" {
		t.Fatalf("my move leaves the start to me: %d starts, %s", n, m.view().Phase)
	}

	f := h.sub("PROJ-96", SubSpec{Route: "brief"})
	f.move("Answer")
	h.fx.startErr = errors.New("herdr is not running")
	h.signals("PROJ-96", SignalFact{Sub: "a", Name: "answered", Done: true})
	if reqs := h.show("PROJ-96").Requests; len(reqs) != 1 || !strings.Contains(reqs[0].Text, "tq run PROJ-96/a") {
		t.Fatalf("a failed start is a request with the command: %+v", reqs)
	}
}
