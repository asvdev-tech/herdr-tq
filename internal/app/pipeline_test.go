package app

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/model"
)

var (
	modelSeed  = flag.Uint64("seed", 0, "TestPipelineModel: run a single seed")
	modelSteps = flag.Int("steps", 150, "TestPipelineModel: steps per seed")
)

// Model test: random actions by me, agents, hc and the watcher on one task, board invariants after each step.
// Reproduce a failed seed: go test ./internal/app -run TestPipelineModel -seed=N -v.
func TestPipelineModel(t *testing.T) {
	t.Parallel()
	seeds := []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	if testing.Short() {
		seeds = seeds[:2]
	}
	if *modelSeed != 0 {
		seeds = []uint64{*modelSeed}
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			m := &pipelineModel{h: newHarness(t), rnd: rand.New(rand.NewPCG(seed, seed))}
			m.h.fx.dead = map[string]bool{}
			m.subs = []*subH{
				m.h.sub("PROJ-1", SubSpec{Suffix: "a", Route: "quick", Repo: m.h.repo()}),
				m.h.sub("PROJ-1", SubSpec{Suffix: "b", Route: "image", Repo: m.h.repo()}),
				m.h.sub("PROJ-1", SubSpec{Suffix: "c", Route: "feature-service", Repo: m.h.repo(), Skip: []string{"Research"}}),
			}
			for range *modelSteps {
				m.step()
				m.check()
			}
		})
	}
}

type pipelineModel struct {
	h    *harness
	rnd  *rand.Rand
	subs []*subH
	log  []string // scenario steps, for the failure message
}

func pick[T any](m *pipelineModel, xs []T) T { return xs[m.rnd.IntN(len(xs))] }

// step does one random action. A tq refusal (against the rules) is a normal outcome; a store error or a
// panic is not.
func (m *pipelineModel) step() {
	h, s := m.h, pick(m, m.subs)
	run := s.view().Run
	running := run != nil && run.Status == model.RunRunning
	var err error
	act := func(name string, f func() error) {
		m.log = append(m.log, fmt.Sprintf("%s %s", s.suffix, name))
		defer func() {
			if r := recover(); r != nil {
				m.fail("panic: %v", r)
			}
		}()
		err = f()
	}
	switch m.rnd.IntN(19) {
	case 0, 1:
		stage := pick(m, h.a.cfg.Routes[s.view().Route]).Name
		act("move "+stage, func() error { _, err := h.a.MoveSub(h.ctx, s.key, s.suffix, stage, "model"); return err })
	case 2, 3:
		act("start", func() error { _, err := h.a.StartAgent(h.ctx, s.key, s.suffix); return err })
	case 4, 5:
		if running {
			outcome := pick(m, []model.Outcome{"success", "success", "pass", "changes", "fail", "degraded"})
			act("report "+string(outcome), func() error { _, err := h.a.Report(h.ctx, run.ID, "", outcome, "summary", ""); return err })
		}
	case 6:
		if running {
			act("ask", func() error { _, err := h.a.Ask(h.ctx, run.ID, "", "question?"); return err })
		}
	case 7:
		if running {
			url := fmt.Sprintf("https://bitbucket.example.com/projects/PROJ/repos/x/pull-requests/%d", 10+m.rnd.IntN(3))
			act("link pr", func() error { _, err := h.a.LinkPR(h.ctx, run.ID, "", url); return err })
		}
	case 8:
		if reqs := h.show(s.key).Requests; len(reqs) > 0 {
			r := pick(m, reqs)
			act("resolve "+string(r.Kind), func() error { _, err := h.a.Resolve(h.ctx, r.ID, "answer"); return err })
		}
	case 9:
		if terms := m.terminals(); len(terms) > 0 {
			term := pick(m, terms)
			switch m.rnd.IntN(3) {
			case 0:
				act("close tab "+term, func() error { return h.fx.Close(h.ctx, term) })
			default:
				dead := !h.fx.dead[term]
				act(fmt.Sprintf("agent in %s exited=%v", term, dead), func() error { h.fx.dead[term] = dead; return nil })
			}
		}
	case 10:
		act("watch agents", func() error { return errorsOf(h.a.WatchAgents(h.ctx)) })
	case 11:
		f := PRFact{Sub: s.suffix, Repo: "PROJ/x", Number: 10 + m.rnd.IntN(3), URL: "u",
			State: pick(m, []string{"open", "open", "merged"}), Head: pick(m, []string{"aaa1111", "bbb2222"}),
			CI: pick(m, []string{"ok", "failed", "running"})}
		if m.rnd.IntN(2) == 0 {
			f.AutoReviewDone, f.AutoReviewCommit, f.AutoReviewFindings = true, f.Head, m.rnd.IntN(3)
		}
		if f.CI == "failed" {
			f.FailedBuilds = []Build{{Name: "x / test", URL: "https://ci.example.com/b/1"}}
		}
		act(fmt.Sprintf("pr %+v", f), func() error { return h.w.ApplyPRs(h.ctx, h.taskID(s.key), []PRFact{f}) })
	case 12:
		f := ReleaseFact{Sub: s.suffix, Started: true, Deployed: m.rnd.IntN(2) == 0, Version: pick(m, []string{"v1", "v2"})}
		act(fmt.Sprintf("release %+v", f), func() error { return h.w.ApplyRelease(h.ctx, h.taskID(s.key), f) })
	case 13:
		act("stop agents", func() error { _, err := h.a.StopAgents(h.ctx, s.key, s.suffix); return err })
	case 14:
		act("start fresh", func() error { _, err := h.a.StartFresh(h.ctx, s.key, s.suffix); return err })
	case 15:
		act("attach", func() error { _, err := h.a.AttachAgent(h.ctx, s.key, s.suffix); return err })
	case 16:
		f := ImageFact{Sub: s.suffix, Images: []string{"team/x:1"}}
		if m.rnd.IntN(2) == 0 {
			f.Missing = f.Images
		}
		act(fmt.Sprintf("images %+v", f), func() error { return h.w.ApplyImages(h.ctx, h.taskID(s.key), []ImageFact{f}) })
	case 17:
		act("remind release", func() error { return h.w.RemindRelease(h.ctx, time.Nanosecond) })
	case 18:
		if m.rnd.IntN(10) == 0 {
			act("cancel", func() error { _, err := h.a.CancelSub(h.ctx, s.key, s.suffix, "model"); return err })
		}
	}
	if err != nil {
		m.log[len(m.log)-1] += " → " + err.Error()
	}
	if err != nil && internal(err) {
		m.fail("store error: %v", err)
	}
}

// terminals are the tabs hc still knows.
func (m *pipelineModel) terminals() []string {
	var out []string
	for term := range m.h.fx.spaceOf {
		if !m.h.fx.gone[term] {
			out = append(out, term)
		}
	}
	slices.Sort(out)
	return out
}

func errorsOf(errs []error) error {
	for _, err := range errs {
		if internal(err) {
			return err
		}
	}
	return nil
}

func internal(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "constraint") || strings.Contains(msg, "sql") || strings.Contains(msg, "database")
}

// check verifies board invariants after a step.
func (m *pipelineModel) check() {
	h := m.h
	v := h.show("PROJ-1")
	if _, err := h.a.Board(h.ctx, ScopeBoard); err != nil {
		m.fail("board does not build: %v", err)
	}
	active := map[string]bool{"": true}
	for _, s := range v.Subtasks {
		active[s.Suffix] = s.Status == model.SubActive
	}
	open := map[string]int{}
	for _, r := range v.Requests {
		if !active[r.Sub] {
			m.fail("%s: subtask closed, but request %s is open: %s", r.Sub, r.Kind, r.Text)
		}
		if r.Kind != model.ReqQuestion {
			open[r.Sub+"/"+string(r.Kind)]++
		}
	}
	for k, n := range open {
		if n > 1 {
			m.fail("request %s is open %d times", k, n)
		}
	}
	for _, s := range v.Subtasks {
		running := s.Run != nil && s.Run.Status == model.RunRunning
		switch {
		case h.a.cfg.Routes[s.Route].Index(s.Stage) < 0:
			m.fail("%s: stage %s is not in route %s", s.Suffix, s.Stage, s.Route)
		case s.Phase == model.PhaseRunning && !running:
			m.fail("%s: phase running without a working agent: %+v", s.Suffix, s.Run)
		// A watcher stage is shared with the agent: one woken for review works in phase waiting.
		case running && s.Phase != model.PhaseRunning && !(s.Phase == model.PhaseWaiting && s.Run.Stage == s.Stage):
			m.fail("%s: agent is working, but phase is %s: %+v", s.Suffix, s.Phase, s.Run)
		case running && s.Status != model.SubActive:
			m.fail("%s: subtask is %s, but the agent is still working: %+v", s.Suffix, s.Status, s.Run)
		}
	}
}

func (m *pipelineModel) fail(format string, args ...any) {
	m.h.Helper()
	m.h.Fatalf("%s\nsteps:\n  %s", fmt.Sprintf(format, args...), strings.Join(m.log, "\n  "))
}
