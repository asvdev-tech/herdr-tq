package app

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"

	"go.asvdev.tech/herdr-tq/internal/facts"
)

// Watcher facts and targets live in package facts: both sources and the app know them.
type (
	PRFact      = facts.PRFact
	WatchSub    = facts.WatchSub
	WatchTarget = facts.WatchTarget
	ReleaseFact = facts.ReleaseFact
	Build       = facts.Build
	ImageFact   = facts.ImageFact
	NoticeFact  = facts.NoticeFact
)

func (a *App) WatchTargets(ctx context.Context) ([]WatchTarget, error) {
	var out []WatchTarget
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		tasks, err := tx.Tasks(false)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if t.Status != model.TaskInProgress {
				continue
			}
			subs, err := tx.Subs(t.ID)
			if err != nil {
				return err
			}
			prs, err := tx.PRs(t.ID)
			if err != nil {
				return err
			}
			wt := WatchTarget{TaskID: t.ID, Key: t.Key(), Known: map[string]string{}}
			if t.Ticket != "" {
				wt.Tickets = append(wt.Tickets, t.Ticket)
			}
			for _, p := range prs {
				wt.Known[model.PRKey(p.Repo, p.Number)] = p.State
			}
			commits, err := tx.Commits(t.ID)
			if err != nil {
				return err
			}
			for _, s := range subs {
				if s.Status != model.SubActive {
					continue
				}
				st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
				ws := WatchSub{Suffix: s.Suffix, Until: st.Until, Signal: st.Signal, Release: a.cfg.Routes[s.Route].Release(), StartAfter: st.StartAfter, Phase: s.Phase,
					Branch: branchName(t, s)}
				if s.Repo != "" {
					ws.Clone = config.Expand(s.Repo)
				}
				for _, c := range commits {
					if c.Sub == s.Suffix {
						ws.Commits = append(ws.Commits, facts.Commit{Repo: c.Repo, SHA: c.SHA, Branch: c.Branch})
					}
				}
				for _, p := range prs {
					if p.Sub == s.Suffix {
						ws.PRs = append(ws.PRs, facts.PR{Repo: p.Repo, Number: p.Number, URL: p.URL, State: p.State,
							Head: p.Head, CI: p.CI, OpenThreads: p.OpenThreads, MergeCommit: p.MergeCommit})
					}
				}
				wt.Subs = append(wt.Subs, ws)
			}
			out = append(out, wt)
		}
		return nil
	})
	return out, err
}

// ApplyPRs stores the task's PR facts and acts on them: moves on merge, requests about CI and broken
// dependencies. All in one transaction and under the same rules as manual actions.
func (a *App) ApplyPRs(ctx context.Context, taskID int64, facts []PRFact) error {
	var wakes []wake
	var moves []moved
	live, err := a.liveAuthors(ctx, taskID)
	if err != nil {
		return err
	}
	err = a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByID(taskID)
		if err != nil {
			return err
		}
		subs, err := tx.Subs(t.ID)
		if err != nil {
			return err
		}
		bySuffix := map[string]store.Subtask{}
		for _, s := range subs {
			bySuffix[s.Suffix] = s
		}
		before, err := tx.PRs(t.ID)
		if err != nil {
			return err
		}
		prev := map[string]store.PR{}
		for _, p := range before {
			prev[model.PRKey(p.Repo, p.Number)] = p
		}

		justMerged := map[string]bool{}
		for _, f := range facts {
			var subID *int64
			if s, ok := bySuffix[f.Sub]; ok && f.Sub != "" {
				subID = &s.ID
			}
			p := store.PR{Repo: f.Repo, Number: f.Number, URL: f.URL, State: f.State, Head: f.Head, CI: f.CI, OpenThreads: f.OpenThreads, MergeCommit: f.MergeCommit}
			if err := tx.UpsertPR(t.ID, subID, p, f.Source); err != nil {
				return err
			}
			old, seen := prev[model.PRKey(f.Repo, f.Number)]
			if f.State == "merged" && old.State != "merged" {
				justMerged[model.PRKey(f.Repo, f.Number)] = true
			}
			ev := ""
			switch {
			case !seen:
				ev = "pr.opened"
			case old.State != f.State:
				ev = "pr." + f.State
			case old.CI != f.CI && f.CI == "failed":
				ev = "ci.failed"
			}
			if ev != "" {
				if err := tx.AddEvent(t.ID, subID, a.Actor, ev, payload(map[string]any{"repo": f.Repo, "number": f.Number, "url": f.URL})); err != nil {
					return err
				}
			}
		}

		after, err := tx.PRs(t.ID)
		if err != nil {
			return err
		}
		for _, s := range subs {
			if s.Status != model.SubActive {
				continue
			}
			var mine []store.PR
			merging := false
			for _, p := range after {
				if p.Sub == s.Suffix {
					mine = append(mine, p)
					merging = merging || justMerged[model.PRKey(p.Repo, p.Number)]
				}
			}
			ci, err := a.ciFailure(tx, t, s, mine, facts, live)
			if err != nil {
				return err
			}
			review, err := a.autoReview(tx, t, s, facts, live)
			if err != nil {
				return err
			}
			problems, err := a.prProblems(tx, t, s, facts, live)
			if err != nil {
				return err
			}
			if w, ok := joinWakes(review, problems, ci); ok {
				wakes = append(wakes, w)
			}
			// Move only on a fresh merge: I may have returned a subtask with long-merged PRs to Dev myself.
			if !merging {
				continue
			}
			to, err := a.advanceOnMerge(tx, t, s, mine)
			if err != nil {
				return err
			}
			if to != "" {
				moves = append(moves, moved{t.Key(), s.Suffix, to})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.autostartAll(ctx, moves)
	return a.deliver(ctx, wakes)
}

// deliver sends the wake-ups after the transaction: a closed tab restarts its session.
func (a *App) deliver(ctx context.Context, wakes []wake) error {
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return nil
	}
	for _, w := range wakes {
		w.text += a.ciDigest(ctx, w.builds)
		if w.resume != nil {
			if err := a.resumeAuthor(ctx, w); err != nil {
				return i18n.Errorf("start agent %s/%s: %w", w.task.Key(), w.sub.Suffix, err)
			}
			continue
		}
		if err := a.Runtime.Exec.Send(ctx, w.terminal, w.text); err != nil {
			return i18n.Errorf("wake agent %s: %w", w.terminal, err)
		}
	}
	return nil
}

type wake struct {
	terminal, text string
	resume         *store.Run // the tab was closed: restart the agent, continuing its session
	task           store.Task
	sub            store.Subtask
	reasons        []model.RequestKind // requests to me that the wake-up closes
	builds         []Build             // failed builds: a CI digest is appended to the text
}

func (w wake) empty() bool { return w.terminal == "" && w.resume == nil }

// joinWakes: one author for all reasons, as several wake-ups would reopen a closed tab several times. CI goes
// last so the build digest appended at the end sits next to its links.
func joinWakes(ws ...wake) (wake, bool) {
	var out wake
	for _, w := range ws {
		switch {
		case w.empty():
		case out.empty():
			out = w
		default:
			out.text += "\n\n" + w.text
			out.reasons = append(out.reasons, w.reasons...)
			out.builds = append(out.builds, w.builds...)
		}
	}
	return out, !out.empty()
}

// ciDigest summarizes failed builds; if unavailable, the links are enough and the agent looks itself.
func (a *App) ciDigest(ctx context.Context, builds []Build) string {
	if a.Runtime.CIDigest == nil {
		return ""
	}
	var b strings.Builder
	for _, build := range builds {
		if d, err := a.Runtime.CIDigest(ctx, build.URL); err == nil {
			fmt.Fprintf(&b, "\n\n%s — %s", build.Name, d)
		}
	}
	return b.String()
}

func reviewedHead(f PRFact) bool {
	return f.AutoReviewDone && f.AutoReviewCommit != "" && f.Head != "" &&
		(strings.HasPrefix(f.Head, f.AutoReviewCommit) || strings.HasPrefix(f.AutoReviewCommit, f.Head))
}

// autoReview: the automated review of head is done. Findings wake the subtask agent (or request me if none); a
// mergeable PR means "ready to merge". A request I closed for the same head is not repeated.
func (a *App) autoReview(tx *store.Tx, t store.Task, s store.Subtask, facts []PRFact, live map[string]bool) (wake, error) {
	var findings, ready []string
	heads, readyHeads := "", ""
	for _, f := range facts {
		if f.Sub != s.Suffix || f.State != "open" {
			continue
		}
		reviewed := reviewedHead(f)
		if reviewed {
			heads += f.Head
		}
		if reviewed && f.AutoReviewFindings > 0 {
			findings = append(findings, fmt.Sprintf("%s #%d (%s): %d", f.Repo, f.Number, f.URL, f.AutoReviewFindings))
		}
		if mergeable(f, reviewed) {
			ready = append(ready, fmt.Sprintf("%s #%d", f.Repo, f.Number))
			readyHeads += f.Head
		}
	}
	if len(ready) > 0 {
		if _, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqMergeReady, i18n.T("Review passed and the build is green — ready to merge: %s", strings.Join(ready, ", ")), "ready"+readyHeads); err != nil {
			return wake{}, err
		}
	} else if _, err := tx.CloseRequests(t.ID, &s.ID, model.ReqMergeReady); err != nil {
		return wake{}, err
	}
	if len(findings) == 0 {
		_, err := tx.CloseRequests(t.ID, &s.ID, model.ReqAutoReview)
		return wake{}, err
	}
	created, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqAutoReview, i18n.T("Automated review finished, comments: %s.", strings.Join(findings, "; ")), heads)
	st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
	skill := a.cfg.OnCommentsFor(t.Profile, st)
	if err != nil || !created || skill == "" {
		return wake{}, err
	}
	return a.wakeAuthor(tx, t, s, live, model.ReqAutoReview, reviewText(a.skillRef(t.Profile, skill), findings), nil)
}

// mergeable: the hosting's own verdict when the adapter knows it — only it knows which approvals and which
// comments block a merge; otherwise a clean automated review or an approval, a green build and no conflict.
func mergeable(f PRFact, reviewed bool) bool {
	if f.CanMerge != nil {
		return *f.CanMerge
	}
	return f.CI == "ok" && !f.Conflict && f.Review != "changes" &&
		(reviewed && f.AutoReviewFindings == 0 || f.Review == "approved")
}

// prProblems: a conflict with the target branch or people asking for changes — a request to me, once per head;
// a stage with wake also wakes the code author.
func (a *App) prProblems(tx *store.Tx, t store.Task, s store.Subtask, facts []PRFact, live map[string]bool) (wake, error) {
	checks := []struct {
		kind model.RequestKind
		text func(prs string) string
		hit  func(PRFact) bool
	}{
		{model.ReqConflict, func(prs string) string { return i18n.T("PR conflicts with the target branch: %s", prs) },
			func(f PRFact) bool { return f.Conflict }},
		{model.ReqChanges, func(prs string) string { return i18n.T("Reviewers asked for changes: %s", prs) },
			func(f PRFact) bool { return f.Review == "changes" }},
	}
	st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
	skill := a.cfg.OnCommentsFor(t.Profile, st)
	var out wake
	for _, c := range checks {
		var prs []string
		heads := ""
		for _, f := range facts {
			if f.Sub == s.Suffix && f.State == "open" && c.hit(f) {
				prs = append(prs, fmt.Sprintf("%s #%d (%s)", f.Repo, f.Number, f.URL))
				heads += f.Head
			}
		}
		if len(prs) == 0 {
			if _, err := tx.CloseRequests(t.ID, &s.ID, c.kind); err != nil {
				return wake{}, err
			}
			continue
		}
		text := c.text(strings.Join(prs, ", "))
		created, err := tx.OpenRequestOnce(t.ID, &s.ID, c.kind, text, string(c.kind)+heads)
		if err != nil {
			return wake{}, err
		}
		if !created || skill == "" {
			continue
		}
		w, err := a.wakeAuthor(tx, t, s, live, c.kind, withSkill(text, a.skillRef(t.Profile, skill)), nil)
		if err != nil {
			return wake{}, err
		}
		out, _ = joinWakes(out, w)
	}
	return out, nil
}

// wakeAuthor wakes whoever wrote the code (it remembers why) and closes the kind request. A closed tab is
// restarted; if there is nobody to start, the request to me stays.
func (a *App) wakeAuthor(tx *store.Tx, t store.Task, s store.Subtask, live map[string]bool, kind model.RequestKind, text string, builds []Build) (wake, error) {
	run, err := a.author(tx, s)
	if err != nil || run.Terminal == "" {
		return wake{}, err
	}
	w := wake{terminal: run.Terminal, text: text, reasons: []model.RequestKind{kind}, builds: builds}
	if !live[run.Terminal] {
		return wake{resume: &run, task: t, sub: s, text: text, reasons: []model.RequestKind{kind}, builds: builds}, nil
	}
	if _, err := tx.CloseRequests(t.ID, &s.ID, kind); err != nil {
		return wake{}, err
	}
	if _, err := tx.ActiveRun(s.ID); err == nil {
		return w, nil // the agent is working anyway, just tell it
	}
	// A new run in the same terminal: through it the agent asks and reports.
	woken, err := tx.InsertRun(store.Run{SubID: s.ID, Stage: s.Stage, Mode: model.RunTab, Agent: run.Agent, Terminal: run.Terminal, Session: run.Session})
	if err != nil {
		return wake{}, err
	}
	return w, tx.AddEvent(t.ID, &s.ID, a.Actor, "agent.woken", payload(map[string]any{"run": woken.ID, "reason": kind}))
}

// liveAuthors: whether the subtask authors' tabs are alive; checked before the transaction so the database
// is not held for writing while hc runs.
func (a *App) liveAuthors(ctx context.Context, taskID int64) (map[string]bool, error) {
	var terms []string
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		subs, err := tx.Subs(taskID)
		for _, s := range subs {
			if run, err := a.author(tx, s); err == nil && run.Terminal != "" {
				terms = append(terms, run.Terminal)
			}
		}
		return err
	})
	live := map[string]bool{}
	for _, term := range terms {
		live[term] = a.terminalLive(ctx, term)
	}
	return live, err
}

// author is whom to wake on comments: the last run of the session started by the wake stage (model.Route.Session).
func (a *App) author(tx *store.Tx, s store.Subtask) (store.Run, error) {
	route := a.cfg.Routes[s.Route]
	cur, _ := route.Stage(s.Stage)
	if cur.Wake == "" {
		return store.Run{}, nil
	}
	runs, err := tx.SubRuns(s.ID)
	var last store.Run
	for _, r := range runs {
		if resumable(r) && route.Session(r.Stage) == route.Session(cur.Wake) {
			last = r
		}
	}
	return last, err
}

// ApplyRelease moves subtasks on release facts: a start moves on from waiting for release, a rollout
// starts the post-release check (an agent, or a request to me if I check myself).
func (a *App) ApplyRelease(ctx context.Context, taskID int64, f ReleaseFact) error {
	var woken wake
	var move *moved
	var live map[string]bool
	if f.Failed { // only a failure wakes anyone; checking tabs on every pass would be wasted hc calls
		var err error
		if live, err = a.liveAuthors(ctx, taskID); err != nil {
			return err
		}
	}
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByID(taskID)
		if err != nil {
			return err
		}
		s, err := tx.SubBySuffix(t.ID, f.Sub)
		if err != nil {
			return err
		}
		if f.Failed {
			text := i18n.T("Release failed: %s", cmp.Or(f.Failure, i18n.T("the adapter gave no reason")))
			var builds []Build
			if f.URL != "" {
				text += "\n- " + f.URL
				builds = []Build{{Name: f.Version, URL: f.URL}}
			}
			created, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqReleaseFail, text, "failed:"+f.Version)
			if err != nil || !created {
				return err
			}
			if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "release.failed", payload(map[string]any{"version": f.Version, "failure": f.Failure, "url": f.URL})); err != nil {
				return err
			}
			st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
			skill := a.cfg.OnCIFor(t.Profile, st)
			if skill == "" {
				return nil
			}
			woken, err = a.wakeAuthor(tx, t, s, live, model.ReqReleaseFail, withSkill(text, a.skillRef(t.Profile, skill)), builds)
			return err
		}
		if _, err := tx.CloseRequests(t.ID, &s.ID, model.ReqReleaseFail); err != nil {
			return err
		}
		route := a.cfg.Routes[s.Route]
		st, _ := route.Stage(s.Stage)
		if wait := model.Waits[st.Until]; wait.Release && f.Started {
			next, ok := route.Next(s.Stage, s.Skipped)
			if !ok {
				return nil
			}
			if _, err := a.moveTx(tx, t, s, next.Name, wait.MovedText(f.Version)); err != nil {
				return err
			}
			move = &moved{t.Key(), s.Suffix, next.Name}
			if s, err = tx.SubByID(s.ID); err != nil {
				return err
			}
			st = next
			if next.Requires == model.RequiresCheck && s.CheckText == "" {
				if _, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqCheckMissing, i18n.T("Release %s started, but what to check after it is not set", f.Version), ""); err != nil {
					return err
				}
			}
		}
		if st.StartAfter != model.StartAfterReleaseDeployed || s.Phase != model.PhaseWaiting || !f.Deployed {
			return nil
		}
		at := f.DeployedAt
		if err := tx.UpdateSubDeployed(s.ID, model.PhaseReady, at); err != nil {
			return err
		}
		if err := tx.AddEvent(t.ID, &s.ID, a.Actor, "release.deployed", payload(map[string]any{"version": f.Version, "at": at})); err != nil {
			return err
		}
		if a.cfg.Checks[s.CheckTemplate].By == config.CheckByMe {
			_, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqCheckMe, i18n.T("Release %s deployed. Check it yourself: %s", f.Version, s.CheckText), "")
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if move != nil {
		a.autostartAll(ctx, []moved{*move})
	}
	if woken.empty() {
		return nil
	}
	return a.deliver(ctx, []wake{woken})
}

// ciFailure: the build of the subtask PR head failed — a request to me with build links; a stage with on_ci
// also wakes the code author. Once per head: a closed request for the same commit is not repeated.
func (a *App) ciFailure(tx *store.Tx, t store.Task, s store.Subtask, prs []store.PR, facts []PRFact, live map[string]bool) (wake, error) {
	var failed []string
	heads := ""
	for _, p := range prs {
		if p.State == "open" && p.CI == "failed" {
			failed = append(failed, fmt.Sprintf("%s #%d (%s)", p.Repo, p.Number, p.URL))
			heads += p.Head
		}
	}
	if len(failed) == 0 {
		_, err := tx.CloseRequests(t.ID, &s.ID, model.ReqCIFailed)
		return wake{}, err
	}
	var builds []Build
	text := i18n.T("CI build failed: %s", strings.Join(failed, ", "))
	for _, f := range facts {
		if f.Sub == s.Suffix && f.State == "open" && f.CI == "failed" {
			builds = append(builds, f.FailedBuilds...)
		}
	}
	for _, b := range builds {
		text += "\n- " + b.Name + ": " + b.URL
	}
	created, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqCIFailed, text, heads)
	st, _ := a.cfg.Routes[s.Route].Stage(s.Stage)
	skill := a.cfg.OnCIFor(t.Profile, st)
	if err != nil || !created || skill == "" {
		return wake{}, err
	}
	return a.wakeAuthor(tx, t, s, live, model.ReqCIFailed, withSkill(text, a.skillRef(t.Profile, skill)), builds)
}

// advanceOnMerge: all subtask PRs are closed and at least one is merged, so the subtask leaves the merge
// stage, even if it was moved by hand and sits earlier (facts win).
func (a *App) advanceOnMerge(tx *store.Tx, t store.Task, s store.Subtask, prs []store.PR) (string, error) {
	if len(prs) == 0 {
		return "", nil
	}
	merged := false
	for _, p := range prs {
		switch p.State {
		case "open":
			return "", nil
		case "merged":
			merged = true
		}
	}
	if !merged {
		return "", nil
	}
	route := a.cfg.Routes[s.Route]
	at := -1
	for i, st := range route {
		if st.Until == model.UntilPRsMerged {
			at = i
			break
		}
	}
	if at < 0 || route.Index(s.Stage) > at {
		return "", nil
	}
	next, ok := route.Next(route[at].Name, s.Skipped)
	if !ok {
		return "", nil
	}
	// The merge already happened off the board: a rule violation is recorded as the reason, not refused.
	// The move closes the subtask's requests, so the dependency request comes after it.
	if _, err := a.moveTx(tx, t, s, next.Name, i18n.T("PR merged")); err != nil {
		return "", err
	}
	return next.Name, a.depViolation(tx, t, s)
}

func (a *App) depViolation(tx *store.Tx, t store.Task, s store.Subtask) error {
	all, err := tx.Subs(t.ID)
	if err != nil {
		return err
	}
	siblings := map[int64]store.Subtask{}
	for _, x := range all {
		siblings[x.ID] = x
	}
	deps, err := a.depsOf(tx, s, siblings)
	if err != nil {
		return err
	}
	var open []string
	for _, d := range deps {
		if !d.Satisfied() {
			open = append(open, d.String())
		}
	}
	if len(open) == 0 {
		return nil
	}
	_, err = tx.OpenRequestOnce(t.ID, &s.ID, model.ReqDepViolated, i18n.T("%s was merged before these were done: %s", s.Suffix, strings.Join(open, ", ")), "")
	return err
}

func (a *App) terminalLive(ctx context.Context, term string) bool {
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return false
	}
	st, err := a.Runtime.Exec.State(ctx, term)
	return err == nil && st.Live
}

func withSkill(text, skill string) string {
	return text + "\n\n" + i18n.T("Sort it out with the skill %s.", skill)
}

func reviewText(skill string, findings []string) string {
	return i18n.T("Automated review finished with comments: %s. Sort them out with the skill %s: what to fix, what not and why — and ask me here before fixing.",
		strings.Join(findings, "; "), skill)
}

// ApplyNotices opens a request for each new notice and, given the full list, closes those no longer reported.
// The key includes the tone: a notice that changed tone is a new request.
func (a *App) ApplyNotices(ctx context.Context, taskID int64, notices []NoticeFact, complete bool) error {
	if len(notices) == 0 && !complete {
		return nil
	}
	return a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByID(taskID)
		if err != nil {
			return err
		}
		var keep []string
		for _, n := range notices {
			kind, _ := model.NoticeKind(n.Tone)
			var subID *int64
			if n.Sub != "" {
				s, err := tx.SubBySuffix(t.ID, n.Sub)
				if err != nil {
					return err
				}
				subID = &s.ID
			}
			dedupe := "notice:" + string(n.Tone) + ":" + n.Key
			keep = append(keep, dedupe)
			if _, err := tx.OpenKeyedRequest(t.ID, subID, kind, n.Text, dedupe); err != nil {
				return err
			}
		}
		if !complete {
			return nil
		}
		return tx.CloseRequestsExcept(t.ID, nil, []model.RequestKind{model.ReqNoticeBroken, model.ReqNoticeAnswer, model.ReqNoticeOK}, keep)
	})
}

// ApplyImages: once all subtask images are published it moves on; if the PRs have no images, I am called.
func (a *App) ApplyImages(ctx context.Context, taskID int64, facts []ImageFact) error {
	var moves []moved
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByID(taskID)
		if err != nil {
			return err
		}
		for _, f := range facts {
			s, err := tx.SubBySuffix(t.ID, f.Sub)
			if err != nil {
				return err
			}
			route := a.cfg.Routes[s.Route]
			st, _ := route.Stage(s.Stage)
			if st.Until != model.UntilImagePublished || s.Status != model.SubActive {
				continue
			}
			if len(f.Images) == 0 {
				_, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqNoImage,
					i18n.T("The image adapter found no images in the subtask PRs — I do not know which to wait for. Move it on yourself when the image appears"), "no_image")
				if err != nil {
					return err
				}
				continue
			}
			if len(f.Missing) > 0 {
				continue
			}
			next, ok := route.Next(s.Stage, s.Skipped)
			if !ok {
				continue
			}
			if _, err := a.moveTx(tx, t, s, next.Name, model.Waits[st.Until].MovedText(strings.Join(f.Images, ", "))); err != nil {
				return err
			}
			moves = append(moves, moved{t.Key(), s.Suffix, next.Name})
		}
		return nil
	})
	if err == nil {
		a.autostartAll(ctx, moves)
	}
	return err
}
