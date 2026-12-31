package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// TaskDoc is the whole task for tq edit: the document is the full state, not a patch, so an empty or missing
// field means empty. Stages and statuses are only shown here; commands with rules change them.
type TaskDoc struct {
	Base    string     `toml:"base"`
	Title   string     `toml:"title"`
	Ticket  string     `toml:"ticket"`
	Profile string     `toml:"profile"`
	Check   []CheckDoc `toml:"check"`
	Sub     []SubDoc   `toml:"sub"`
}

type CheckDoc struct {
	Text     string `toml:"text"`
	Done     bool   `toml:"done"`
	Promoted string `toml:"promoted"`
}

type SubDoc struct {
	Suffix    string   `toml:"suffix"`
	Title     string   `toml:"title"`
	Status    string   `toml:"status"`
	Route     string   `toml:"route"`
	Stage     string   `toml:"stage"`
	Skip      []string `toml:"skip"`
	After     []string `toml:"after"`
	Repo      string   `toml:"repo"`
	Check     string   `toml:"check"`
	CheckText string   `toml:"check_text"`
	Note      string   `toml:"note"`
	Final     bool     `toml:"final"`
}

type Edited struct {
	Task    TaskView `json:"task"`
	Changes []string `json:"changes"`
}

func (a *App) ExportTask(ctx context.Context, taskRef string) (string, error) {
	var out string
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		doc, err := a.taskDoc(tx, t)
		if err != nil {
			return err
		}
		out = renderDoc(t.Key(), doc)
		return nil
	})
	return out, err
}

func (a *App) taskDoc(tx *store.Tx, t store.Task) (TaskDoc, error) {
	doc := TaskDoc{Title: t.Title, Ticket: t.Ticket, Profile: t.Profile}
	items, err := tx.Checklist(t.ID)
	if err != nil {
		return doc, err
	}
	for _, c := range items {
		doc.Check = append(doc.Check, CheckDoc{Text: c.Text, Done: c.Done, Promoted: c.PromotedTo})
	}
	subs, err := tx.Subs(t.ID)
	if err != nil {
		return doc, err
	}
	deps, err := tx.TaskDeps(t.ID)
	if err != nil {
		return doc, err
	}
	byID := map[int64]store.Subtask{}
	for _, s := range subs {
		byID[s.ID] = s
	}
	for _, s := range subs {
		d := SubDoc{Suffix: s.Suffix, Title: s.Title, Route: s.Route, Stage: s.Stage, Skip: s.Skipped, Repo: s.Repo,
			Check: s.CheckTemplate, CheckText: s.CheckText, Note: s.Note, Final: s.Final}
		if s.Status != model.SubActive {
			d.Status = string(s.Status)
		}
		if c, ok := a.cfg.Checks[s.CheckTemplate]; ok && strings.TrimSpace(c.Text) == s.CheckText {
			d.CheckText = "" // the template text is unchanged, its name is enough
		}
		for _, dep := range deps {
			if dep.SubID != s.ID {
				continue
			}
			on := byID[dep.DependsOn]
			if r := a.cfg.Routes[on.Route]; len(r) > 0 && r[len(r)-1].Name == dep.Until {
				d.After = append(d.After, on.Suffix)
			} else {
				d.After = append(d.After, on.Suffix+":"+dep.Until)
			}
		}
		doc.Sub = append(doc.Sub, d)
	}
	doc.Base = docHash(doc)
	return doc, nil
}

// docHash fingerprints the state: editing a file exported before other changes would silently revert them.
func docHash(doc TaskDoc) string {
	doc.Base = ""
	return fmt.Sprintf("%x", sha256.Sum256([]byte(renderDoc("", doc))))[:12]
}

// ParseTaskDoc rejects unknown fields: otherwise a typo would silently erase a value.
func ParseTaskDoc(text string) (TaskDoc, error) {
	var doc TaskDoc
	md, err := toml.Decode(text, &doc)
	if err != nil {
		return doc, usage("task document: %v", err)
	}
	if extra := md.Undecoded(); len(extra) > 0 {
		keys := make([]string, len(extra))
		for i, k := range extra {
			keys[i] = k.String()
		}
		return doc, usage("unknown fields: %s", strings.Join(keys, ", "))
	}
	return doc, nil
}

// EditTask applies the document in one transaction: all or nothing.
func (a *App) EditTask(ctx context.Context, taskRef string, doc TaskDoc) (Edited, error) {
	var out Edited
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		if err != nil {
			return err
		}
		cur, err := a.taskDoc(tx, t)
		if err != nil {
			return err
		}
		if doc.Base != "" && doc.Base != cur.Base {
			return usage("%s changed after the export — export again (tq edit %s) and carry your edits over", t.Key(), t.Key())
		}
		e := &docEdit{a: a, tx: tx, t: t}
		if err := e.task(doc); err != nil {
			return err
		}
		if err := e.subs(cur, doc.Sub); err != nil {
			return err
		}
		if err := e.checklist(cur.Check, doc.Check); err != nil {
			return err
		}
		out.Changes = e.changes
		out.Task, err = a.taskView(tx, e.t)
		return err
	})
	return out, err
}

type docEdit struct {
	a       *App
	tx      *store.Tx
	t       store.Task
	changes []string
}

func (e *docEdit) changed(format string, args ...any) {
	e.changes = append(e.changes, i18n.T(format, args...))
}

func (e *docEdit) event(sub *store.Subtask, typ string, data map[string]any) error {
	var id *int64
	if sub != nil {
		id = &sub.ID
	}
	return e.tx.AddEvent(e.t.ID, id, e.a.Actor, typ, payload(data))
}

func (e *docEdit) task(doc TaskDoc) error {
	t := e.t
	title := strings.TrimSpace(doc.Title)
	ticket := normTicket(doc.Ticket)
	profile := strings.TrimSpace(doc.Profile)
	if title == "" {
		return usage("title: task title required")
	}
	if _, ok := e.a.cfg.Profiles[profile]; !ok {
		return usage("profile: no profile %q in the config", profile)
	}
	if ticket != "" && !ticketRe.MatchString(ticket) {
		return usage("ticket: %q does not look like PROJ-123, #123 or repo#123", ticket)
	}
	if title != t.Title && ticket == "" {
		switch other, err := e.tx.ActiveTaskByTitle(title); {
		case err == nil && other.ID != t.ID:
			return usage("title: \"%s\" is already taken by %s", title, other.Key())
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	if ticket != t.Ticket && ticket != "" {
		switch other, err := e.tx.TaskByTicket(ticket); {
		case err == nil && other.ID != t.ID:
			return usage("ticket: %s is already linked to %s", ticket, other.LocalKey)
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	if title == t.Title && ticket == t.Ticket && profile == t.Profile {
		return nil
	}
	data := map[string]any{}
	if title != t.Title {
		data["from"], data["title"] = t.Title, title
		e.changed("title: \"%s\"", title)
	}
	if ticket != t.Ticket {
		data["ticket"] = ticket
		e.changed("ticket: %s", cmpOr(ticket, i18n.T("unlinked")))
	}
	if profile != t.Profile {
		data["profile"] = profile
		e.changed("profile: %s", profile)
	}
	t.Title, t.Ticket, t.Profile = title, ticket, profile
	if err := e.tx.UpdateTask(t); err != nil {
		return err
	}
	e.t = t
	return e.event(nil, "task.edited", data)
}

func cmpOr(s, empty string) string {
	if s == "" {
		return empty
	}
	return s
}

// subs matches subtasks by suffix: fields and new ones first, then dependencies (may refer to new ones), then order.
func (e *docEdit) subs(cur TaskDoc, docs []SubDoc) error {
	seen := map[string]bool{}
	for i := range docs {
		d := &docs[i]
		d.Suffix = strings.ToLower(strings.TrimSpace(d.Suffix))
		if seen[d.Suffix] {
			return usage("sub %s: suffix appears twice", d.Suffix)
		}
		seen[d.Suffix] = true
	}
	for _, c := range cur.Sub {
		if !seen[c.Suffix] {
			return usage("sub %s: missing from the document — subtasks are not deleted by editing; to cancel: tq sub cancel %s/%s", c.Suffix, e.t.Key(), c.Suffix)
		}
	}
	old := map[string]SubDoc{}
	for _, c := range cur.Sub {
		old[c.Suffix] = c
	}
	for _, d := range docs {
		var err error
		if c, ok := old[d.Suffix]; ok {
			err = e.updateSub(c, d)
		} else {
			err = e.addSub(d)
		}
		if err != nil {
			return fmt.Errorf("sub %s: %w", d.Suffix, err)
		}
	}
	for _, d := range docs {
		if err := e.deps(old[d.Suffix].After, d); err != nil {
			return fmt.Errorf("sub %s: %w", d.Suffix, err)
		}
	}
	// After the dependencies: the same edit may drop the after that would forbid it.
	for _, d := range docs {
		if err := e.final(d); err != nil {
			return fmt.Errorf("sub %s: %w", d.Suffix, err)
		}
	}
	return e.order(cur.Sub, docs)
}

func (e *docEdit) final(d SubDoc) error {
	s, err := e.tx.SubBySuffix(e.t.ID, d.Suffix)
	if err != nil || s.Final == d.Final {
		return err
	}
	if d.Final {
		e.changed("%s: the final subtask", s.Suffix)
	} else {
		e.changed("%s: no longer the final subtask", s.Suffix)
	}
	return e.a.setFinal(e.tx, e.t, s, d.Final)
}

func (e *docEdit) addSub(d SubDoc) error {
	repo, err := optRepoPath(d.Repo)
	if err != nil {
		return err
	}
	s, _, err := e.a.addSubTx(e.tx, e.t, SubSpec{Suffix: d.Suffix, Title: d.Title, Route: d.Route, Repo: repo, Skip: slices.Clone(d.Skip), Note: d.Note, Final: d.Final})
	if err != nil {
		return err
	}
	if d.Stage != "" && canonicalStage(e.a.cfg.Routes[s.Route], d.Stage) != s.Stage {
		return usage("stage: a new subtask starts at %s, then use tq move", s.Stage)
	}
	e.changed("%s: new subtask \"%s\"", s.Suffix, s.Title)
	if d.Check != "" || d.CheckText != "" {
		return e.check(s, d)
	}
	return nil
}

func (e *docEdit) updateSub(c, d SubDoc) error {
	s, err := e.tx.SubBySuffix(e.t.ID, d.Suffix)
	if err != nil {
		return err
	}
	if d.Status != c.Status {
		return usage("status: read-only — use tq sub cancel or tq move")
	}
	if title := strings.TrimSpace(d.Title); title != s.Title {
		if title == "" {
			return usage("title: subtask title required")
		}
		if err := e.tx.SetSubTitle(s.ID, title); err != nil {
			return err
		}
		e.changed("%s: title \"%s\"", s.Suffix, title)
		if err := e.event(&s, "sub.renamed", map[string]any{"title": title}); err != nil {
			return err
		}
	}
	if note := strings.TrimSpace(d.Note); note != s.Note {
		if err := e.tx.SetSubNote(s.ID, note); err != nil {
			return err
		}
		e.changed("%s: decision note", s.Suffix)
		if err := e.event(&s, "sub.note", map[string]any{}); err != nil {
			return err
		}
	}
	repo, err := optRepoPath(d.Repo)
	if err != nil {
		return err
	}
	// Old subtasks without a repository stay editable; the edit itself must not leave one without it.
	route := strings.TrimSpace(d.Route)
	if r, ok := e.a.cfg.Routes[route]; ok && repo == "" && r.NeedsRepo() && (s.Repo != "" || route != s.Route) {
		return errNoRepo(route)
	}
	if repo != s.Repo {
		if err := e.a.setRepo(e.tx, s, repo, false); err != nil {
			return err
		}
		e.changed("%s: repository %s", s.Suffix, cmpOr(repo, i18n.T("not set")))
		if err := e.event(&s, "sub.repo", map[string]any{"repo": repo}); err != nil {
			return err
		}
	}
	if err := e.route(s, d); err != nil {
		return err
	}
	if d.Check != c.Check || d.CheckText != c.CheckText {
		return e.check(s, d)
	}
	return nil
}

// route changes the route and skips. The stage changes only together with the route, which may lack the
// current one; otherwise tq move moves it under its rules.
func (e *docEdit) route(s store.Subtask, d SubDoc) error {
	routeName := strings.TrimSpace(d.Route)
	r, ok := e.a.cfg.Routes[routeName]
	if !ok {
		return usage("route: no route %q in the config", routeName)
	}
	stage := canonicalStage(r, strings.TrimSpace(d.Stage))
	skip := make([]string, len(d.Skip))
	for i, sk := range d.Skip {
		skip[i] = canonicalStage(r, strings.TrimSpace(sk))
		st, ok := r.Stage(skip[i])
		switch {
		case !ok || !st.Optional:
			return usage("skip: stage %q cannot be skipped in route %s", sk, routeName)
		case skip[i] == stage:
			return usage("skip: the subtask is at %s — the current stage cannot be skipped", stage)
		}
	}
	if routeName == s.Route {
		switch {
		case stage != s.Stage:
			return usage("stage: change the stage with tq move %s/%s %s", e.t.Key(), s.Suffix, stage)
		case slices.Equal(skip, s.Skipped):
			return nil
		}
		if err := e.tx.SetSubRoute(s.ID, routeName, skip); err != nil {
			return err
		}
		e.changed("%s: skipping %s", s.Suffix, cmpOr(strings.Join(skip, ", "), i18n.T("nothing")))
		return e.event(&s, "sub.skip", map[string]any{"skip": skip})
	}

	if s.Status != model.SubActive {
		return usage("route: the subtask is %s — the route no longer matters", s.Status)
	}
	idx := r.Index(stage)
	if idx < 0 {
		return usage("stage: route %s has no stage %q", routeName, d.Stage)
	}
	if _, err := e.tx.ActiveRun(s.ID); err == nil {
		return usage("route: the subtask agent is working — wait for its report or run tq sub stop %s/%s", e.t.Key(), s.Suffix)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	deps, err := e.tx.TaskDeps(e.t.ID)
	if err != nil {
		return err
	}
	for _, dep := range deps {
		if dep.DependsOn == s.ID && r.Index(dep.Until) < 0 {
			other, err := e.tx.SubByID(dep.SubID)
			if err != nil {
				return err
			}
			return usage("route: %s waits for %s until stage %s, but route %s has no such stage — fix after of %s", other.Suffix, s.Suffix, dep.Until, routeName, other.Suffix)
		}
	}
	if err := e.tx.SetSubRoute(s.ID, routeName, skip); err != nil {
		return err
	}
	from := s.Route
	s.Route, s.Stage, s.Phase = routeName, stage, model.EntryPhase(r[idx])
	if err := e.tx.UpdateSubStage(s); err != nil {
		return err
	}
	// Requests of the previous stage (result acceptance, questions) do not apply to the new one.
	closed, err := e.tx.CancelSubRequests(s.ID)
	if err != nil {
		return err
	}
	e.changed("%s: route %s, stage %s", s.Suffix, routeName, stage)
	return e.event(&s, "sub.route", map[string]any{"from": from, "to": routeName, "stage": stage, "skip": skip, "requests_closed": closed})
}

func (e *docEdit) check(s store.Subtask, d SubDoc) error {
	spec := CheckSpec{Template: strings.TrimSpace(d.Check)}
	if text := strings.TrimSpace(d.CheckText); text != "" || spec.Template == "" {
		spec.Text = &text
	}
	text, template, err := e.a.checkOf(s, spec)
	if err != nil {
		return usage("check: %v", err)
	}
	if err := e.tx.UpdateSubCheck(s.ID, text, template); err != nil {
		return err
	}
	e.changed("%s: what to check after the release", s.Suffix)
	return e.event(&s, "sub.check", map[string]any{"template": template, "text": text})
}

func (e *docEdit) deps(was []string, d SubDoc) error {
	if slices.Equal(was, d.After) {
		return nil
	}
	s, err := e.tx.SubBySuffix(e.t.ID, d.Suffix)
	if err != nil {
		return err
	}
	want, err := parseAfter(d.After)
	if err != nil {
		return usage("after: %v", err)
	}
	rows, err := e.tx.Deps(s.ID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		on, err := e.tx.SubByID(row.DependsOn)
		if err != nil {
			return err
		}
		if err := e.a.dropDep(e.tx, e.t, s, on.Suffix); err != nil {
			return err
		}
	}
	for _, w := range want {
		if err := e.a.addDep(e.tx, e.t, s, w.on, w.until); err != nil {
			return fmt.Errorf("after: %w", err)
		}
	}
	e.changed("%s: depends on %s", s.Suffix, cmpOr(strings.Join(d.After, ", "), i18n.T("nothing")))
	return nil
}

// order: the order of [[sub]] blocks is the execution order.
func (e *docEdit) order(cur []SubDoc, docs []SubDoc) error {
	suffix := func(d SubDoc) string { return d.Suffix }
	was, now := mapSlice(cur, suffix), mapSlice(docs, suffix)
	if slices.Equal(now[:len(was)], was) {
		return nil // old ones in place, new ones go to the end anyway
	}
	for i, suf := range now {
		s, err := e.tx.SubBySuffix(e.t.ID, suf)
		if err != nil {
			return err
		}
		if err := e.tx.SetSubRank(s.ID, float64(i+1)); err != nil {
			return err
		}
	}
	e.changed("subtask order: %s", strings.Join(now, ", "))
	return e.event(nil, "sub.ordered", map[string]any{"order": now})
}

func mapSlice[T, U any](xs []T, f func(T) U) []U {
	out := make([]U, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}

func (e *docEdit) checklist(was, now []CheckDoc) error {
	for i := range now {
		now[i].Text = strings.TrimSpace(now[i].Text)
		now[i].Promoted = strings.ToLower(strings.TrimSpace(now[i].Promoted))
	}
	if slices.Equal(was, now) {
		return nil
	}
	specs := make([]store.ChecklistSpec, len(now))
	for i, c := range now {
		if c.Text == "" {
			return usage("check %d: empty item", i+1)
		}
		specs[i] = store.ChecklistSpec{Text: c.Text, Done: c.Done}
		if c.Promoted != "" {
			s, err := e.tx.SubBySuffix(e.t.ID, c.Promoted)
			if err != nil {
				return usage("check %d: promoted — no subtask %s", i+1, c.Promoted)
			}
			specs[i].PromotedTo = s.ID
		}
	}
	if err := e.tx.ReplaceChecklist(e.t.ID, specs); err != nil {
		return err
	}
	text := func(c CheckDoc) string { return c.Text }
	before, after := mapSlice(was, text), mapSlice(now, text)
	added := slices.DeleteFunc(slices.Clone(after), func(s string) bool { return slices.Contains(before, s) })
	removed := slices.DeleteFunc(slices.Clone(before), func(s string) bool { return slices.Contains(after, s) })
	e.changed("checklist: %d added, %d removed, %d total", len(added), len(removed), len(now))
	return e.event(nil, "checklist.edited", map[string]any{"added": added, "removed": removed, "count": len(now)})
}

// renderDoc writes TOML by hand: the toml encoder would fold multiline notes and checks into one line with \n.
func renderDoc(key string, doc TaskDoc) string {
	var b strings.Builder
	if key != "" {
		b.WriteString("# " + i18n.T("tq edit %s — the whole task; save it and tq applies everything in one transaction.", key) + "\n")
		b.WriteString("# " + i18n.T("The order of [[check]] and [[sub]] is the order of items and subtasks. A new [[sub]] is a new subtask.") + "\n")
		b.WriteString("# " + i18n.T("stage changes only together with route; status is read-only; to remove a subtask use tq sub cancel.") + "\n")
	}
	fmt.Fprintf(&b, "base = %s\n\n", tomlStr(doc.Base))
	fmt.Fprintf(&b, "title = %s\nticket = %s\nprofile = %s\n", tomlStr(doc.Title), tomlStr(doc.Ticket), tomlStr(doc.Profile))
	for _, c := range doc.Check {
		fmt.Fprintf(&b, "\n[[check]]\ntext = %s\ndone = %t\n", tomlStr(c.Text), c.Done)
		if c.Promoted != "" {
			fmt.Fprintf(&b, "promoted = %s\n", tomlStr(c.Promoted))
		}
	}
	for _, s := range doc.Sub {
		fmt.Fprintf(&b, "\n[[sub]]\nsuffix = %s\ntitle = %s\n", tomlStr(s.Suffix), tomlStr(s.Title))
		if s.Status != "" {
			fmt.Fprintf(&b, "status = %s\n", tomlStr(s.Status))
		}
		fmt.Fprintf(&b, "route = %s\nstage = %s\nskip = %s\nafter = %s\nrepo = %s\ncheck = %s\n",
			tomlStr(s.Route), tomlStr(s.Stage), tomlList(s.Skip), tomlList(s.After), tomlStr(s.Repo), tomlStr(s.Check))
		if s.CheckText != "" {
			fmt.Fprintf(&b, "check_text = %s\n", tomlStr(s.CheckText))
		}
		fmt.Fprintf(&b, "note = %s\n", tomlStr(s.Note))
		if s.Final {
			b.WriteString("final = true\n")
		}
	}
	return b.String()
}

func tomlList(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = tomlStr(x)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func tomlStr(s string) string {
	if strings.Contains(s, "\n") && !strings.Contains(s, "'''") && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 && r != '\n' && r != '\t' }) {
		return "'''\n" + s + "'''"
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
