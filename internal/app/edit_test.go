package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// doc is the task as a tq edit document, the way a person sees it: export, then parse.
func (h *harness) doc(key string) TaskDoc {
	h.Helper()
	return must(ParseTaskDoc(must(h.a.ExportTask(h.ctx, key))(h)))(h)
}

func (h *harness) edit(key string, doc TaskDoc) Edited {
	h.Helper()
	return must(h.a.EditTask(h.ctx, key, doc))(h)
}

func subDoc(doc *TaskDoc, suffix string) *SubDoc {
	for i := range doc.Sub {
		if doc.Sub[i].Suffix == suffix {
			return &doc.Sub[i]
		}
	}
	return nil
}

// Export and re-apply change nothing, otherwise every save would litter the history.
func TestEditRoundTrip(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-70", SubSpec{Suffix: "a", Note: "Do it \"so\"\nand 'so' \\ with ''' inside"})
	h.sub("PROJ-70", SubSpec{Suffix: "b", Route: "research", After: []string{"a:Dev"}})
	must(h.a.CheckAdd(h.ctx, "PROJ-70", `item with "quotes"`))(t)
	must(h.a.CheckPromote(h.ctx, "PROJ-70", 1, "c", "quick", h.repo()))(t)
	must(h.a.CheckAdd(h.ctx, "PROJ-70", "second"))(t)
	must(h.a.CancelSub(h.ctx, "PROJ-70", "c", "not needed"))(t)
	events := len(must(h.a.Log(h.ctx, "PROJ-70", 100))(t))
	if res := h.edit("PROJ-70", h.doc("PROJ-70")); len(res.Changes) != 0 {
		t.Fatalf("applying the export as is changes nothing: %v", res.Changes)
	}
	if n := len(must(h.a.Log(h.ctx, "PROJ-70", 100))(t)); n != events {
		t.Fatalf("history grew: %d → %d", events, n)
	}
}

// One document changes the title, checklist (edit, delete, order), subtask fields, a new subtask
// depending on another new one, and the execution order.
func TestEditRewritesWholeTask(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.sub("PROJ-71", SubSpec{Suffix: "a"})
	h.sub("PROJ-71", SubSpec{Suffix: "b"})
	for _, c := range []string{"one", "two", "three"} {
		must(h.a.CheckAdd(h.ctx, "PROJ-71", c))(t)
	}
	doc := h.doc("PROJ-71")
	doc.Title, doc.Profile = "New title", "personal"
	doc.Check = []CheckDoc{{Text: "three", Done: true}, {Text: "one, fixed"}}
	subDoc(&doc, "a").Title, subDoc(&doc, "a").Note = "A2", "decided"
	subDoc(&doc, "a").Skip = []string{"Research"}
	doc.Sub = append([]SubDoc{doc.Sub[1], doc.Sub[0]},
		SubDoc{Suffix: "d", Title: "D", Route: "quick", After: []string{"e"}, Repo: h.repo()},
		SubDoc{Suffix: "e", Title: "E", Route: "quick", Repo: h.repo()})
	res := h.edit("PROJ-71", doc)

	v := res.Task
	if v.Title != "New title" || v.Profile != "personal" {
		t.Fatalf("task: %q %q", v.Title, v.Profile)
	}
	var checks []string
	for _, c := range v.Checklist {
		checks = append(checks, c.Text+map[bool]string{true: "+", false: ""}[c.Done])
	}
	if !slices.Equal(checks, []string{"three+", "one, fixed"}) {
		t.Fatalf("checklist: %v", checks)
	}
	var order []string
	for _, s := range v.Subtasks {
		order = append(order, s.Suffix)
	}
	if !slices.Equal(order, []string{"b", "a", "d", "e"}) {
		t.Fatalf("order: %v", order)
	}
	a, d := subView(&v, "a"), subView(&v, "d")
	if a.Title != "A2" || a.Note != "decided" || !slices.Equal(a.Skipped, []string{"Research"}) {
		t.Fatalf("a: %+v", a)
	}
	if len(d.Deps) != 1 || d.Deps[0].On != "e" {
		t.Fatalf("d depends on the new e: %+v", d.Deps)
	}
	if len(res.Changes) == 0 || h.events("PROJ-71", "checklist.edited") != 1 || h.events("PROJ-71", "task.edited") != 1 {
		t.Fatalf("changes and history: %v", res.Changes)
	}
}

// A research that turned into work: the route change puts the subtask on Dev, closes the acceptance
// request, and Dev continues the live research session.
func TestEditRouteResearchToDev(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-72", SubSpec{Suffix: "r", Route: "research", Repo: h.repo()})
	s.move("Research")
	research := s.start()
	research.report("success", "decision in RESEARCH.md")
	doc := h.doc("PROJ-72")
	subDoc(&doc, "r").Route, subDoc(&doc, "r").Stage = "feature-service", "Dev"
	h.edit("PROJ-72", doc)
	if v := s.view(); v.Route != "feature-service" || v.Stage != "Dev" || v.Phase != "ready" {
		t.Fatalf("after the route change: %s %s %s", v.Route, v.Stage, v.Phase)
	}
	if reqs := h.requests("PROJ-72"); len(reqs) != 0 {
		t.Fatalf("research result acceptance does not apply to Dev: %v", reqs)
	}
	dev := s.start()
	if n, _ := h.started(); n != 1 || dev.Terminal != research.Terminal {
		t.Fatalf("Dev continues the research session: %d starts, tab %s", n, dev.Terminal)
	}
}

// What editing cannot do has its own commands with rules; a refusal changes nothing.
func TestEditRejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, want string
		edit       func(h *harness, doc *TaskDoc)
	}{
		{"stage without route", "tq move", func(_ *harness, d *TaskDoc) { subDoc(d, "a").Stage = "Test" }},
		{"subtask missing", "tq sub cancel", func(_ *harness, d *TaskDoc) { d.Sub = d.Sub[1:] }},
		{"suffix twice", "twice", func(_ *harness, d *TaskDoc) { d.Sub = append(d.Sub, d.Sub[0]) }},
		{"status", "read-only", func(_ *harness, d *TaskDoc) { subDoc(d, "a").Status = "done" }},
		{"skip current stage", "current stage cannot be skipped", func(_ *harness, d *TaskDoc) {
			subDoc(d, "b").Route, subDoc(d, "b").Stage, subDoc(d, "b").Skip = "feature-chart", "Research", []string{"Research"}
		}},
		{"required cannot be skipped", "cannot be skipped", func(_ *harness, d *TaskDoc) { subDoc(d, "a").Skip = []string{"Dev"} }},
		{"cycle", "cycle", func(_ *harness, d *TaskDoc) { subDoc(d, "a").After = []string{"b"} }},
		{"route with running agent", "subtask agent is working", func(h *harness, d *TaskDoc) {
			h.sub("PROJ-73", SubSpec{Suffix: "a"}).start()
			*d = h.doc("PROJ-73")
			subDoc(d, "a").Route, subDoc(d, "a").Stage = "quick", "Dev"
		}},
		{"foreign ticket", "already linked", func(h *harness, d *TaskDoc) {
			must(h.a.NewTask(h.ctx, "Y", "PROJ-74", ""))(h)
			d.Ticket = "PROJ-74"
		}},
		{"repository removed", "works with code", func(_ *harness, d *TaskDoc) { subDoc(d, "a").Repo = "" }},
		{"code route without a repository", "works with code", func(h *harness, d *TaskDoc) {
			h.sub("PROJ-73", SubSpec{Suffix: "n", Route: "notes"})
			*d = h.doc("PROJ-73")
			subDoc(d, "n").Route = "quick"
		}},
		{"no profile", "no profile", func(_ *harness, d *TaskDoc) { d.Profile = "nope" }},
		{"empty item", "empty item", func(_ *harness, d *TaskDoc) { d.Check = []CheckDoc{{Text: " "}} }},
		{"stale file", "changed after the export", func(h *harness, _ *TaskDoc) {
			must(h.a.CheckAdd(h.ctx, "PROJ-73", "while the file was open"))(h)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.inDev("PROJ-73", SubSpec{Suffix: "a"})
			h.sub("PROJ-73", SubSpec{Suffix: "b", After: []string{"a"}})
			doc := h.doc("PROJ-73")
			c.edit(h, &doc)
			before := must(h.a.ExportTask(h.ctx, "PROJ-73"))(t)
			_, err := h.a.EditTask(h.ctx, "PROJ-73", doc)
			var ue *UsageError
			if !errors.As(err, &ue) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a refusal with %q, got: %v", c.want, err)
			}
			if after := must(h.a.ExportTask(h.ctx, "PROJ-73"))(t); after != before {
				t.Fatalf("the refusal changed the task:\n%s", after)
			}
		})
	}
}

func TestEditUnknownField(t *testing.T) {
	t.Parallel()
	if _, err := ParseTaskDoc("title = \"x\"\n\n[[sub]]\nsufix = \"a\"\n"); err == nil || !strings.Contains(err.Error(), "sub.sufix") {
		t.Fatalf("a field typo is an error, not a silent empty value: %v", err)
	}
}
