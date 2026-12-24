package sources

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/facts"
)

// script is an sh adapter: saves the stdin task to a file next to it and answers body.
func script(t *testing.T, body string) (argv []string, stdin string) {
	t.Helper()
	dir := t.TempDir()
	stdin = filepath.Join(dir, "stdin.json")
	path := filepath.Join(dir, "adapter")
	os.WriteFile(path, []byte("#!/bin/sh\ncat > "+stdin+"\n"+body+"\n"), 0o755)
	return []string{path, "releases"}, stdin
}

var target = facts.WatchTarget{TaskID: 7, Key: "PROJ-1", Subs: []facts.WatchSub{{Suffix: "a", Phase: "waiting",
	PRs: []facts.PR{{Repo: "team/svc", Number: 12, URL: "u", State: "merged"}}}}}

func TestCommandAdapter(t *testing.T) {
	argv, stdin := script(t, `echo '[{"sub": "a", "started": true, "deployed": true, "version": "v42", "deployed_at": "2026-12-16T12:00:00Z"}]'`)
	got, err := CommandReleases{Command{argv}}.Find(context.Background(), target)
	if err != nil || len(got) != 1 || !got[0].Deployed || got[0].Version != "v42" || got[0].DeployedAt.IsZero() {
		t.Fatalf("release fact: %+v %v", got, err)
	}
	in, _ := os.ReadFile(stdin)
	if !strings.Contains(string(in), `"key":"PROJ-1"`) || !strings.Contains(string(in), `"number":12`) || strings.Contains(string(in), "TaskID") {
		t.Fatalf("task on stdin: %s", in)
	}
}

func TestCommandAdapterRejects(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"exit code":          {"echo 'access denied' >&2; exit 3", "access denied"},
		"not JSON":           {"echo ok", "breaks the contract"},
		"foreign subtask":    {`echo '[{"sub": "z", "started": true}]'`, `no subtask "z"`},
		"deployed unstarted": {`echo '[{"sub": "a", "deployed": true}]'`, "not started"},
	}
	for name, c := range cases {
		argv, _ := script(t, c.body)
		if _, err := (CommandReleases{Command{argv}}).Find(context.Background(), target); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: expected %q, got %v", name, c.want, err)
		}
	}
	argv, _ := script(t, `echo '[{"repo": "team/svc", "number": 12, "url": "u", "state": "closed", "ci": "ok"}]'`)
	if _, err := (CommandPRs{Command{argv}}).Find(context.Background(), target); err == nil || !strings.Contains(err.Error(), "state") {
		t.Errorf("state outside the contract: %v", err)
	}
}

// Builtin by name and with options, external by command; an unknown name is an error.
func TestBuildSources(t *testing.T) {
	if s, err := Build(config.Config{}); err != nil || s.PRs != nil || s.Releases != nil || s.Tracker != nil {
		t.Fatalf("no [adapters] — no sources: %+v %v", s, err)
	}
	cfg := config.Config{Adapters: map[string]config.Adapter{
		"prs":      {Builtin: "gitlab", Options: map[string]string{"host": "git.example.com"}},
		"releases": {Cmd: []string{"x"}},
		"tracker":  {Cmd: []string{"x"}},
	}}
	s, err := Build(cfg)
	if g, ok := s.PRs.(*GitLab); err != nil || !ok || g.Host != "git.example.com" || s.Releases == nil || s.Tracker == nil || s.Images != nil {
		t.Fatalf("adapters: %+v %v", s, err)
	}
	cfg.Adapters = map[string]config.Adapter{"prs": {Builtin: "nope"}}
	if _, err := Build(cfg); err == nil {
		t.Error("an unknown builtin is an error")
	}
}

// Tracker and CI digest: a request on stdin, an object back; the adapter learns the operation from op.
func TestCommandTrackerAndCILog(t *testing.T) {
	argv, stdin := script(t, `grep -q '"op":"issue"' `+"$STDIN"+` && echo '{"summary": "Title", "description": "Text"}'
grep -q '"op":"status"' `+"$STDIN"+` && echo '{"status": "In Progress"}'
grep -q '"op":"transition"' `+"$STDIN"+` && echo '{"moved": true}'
grep -q '"url"' `+"$STDIN"+` && echo '{"digest": "Step 2: exit 1"}'
true`)
	t.Setenv("STDIN", stdin)
	tr := CommandTracker(Command{argv})
	ctx := context.Background()
	if s, d, err := tr.Issue(ctx, "PROJ-1"); err != nil || s != "Title" || d != "Text" {
		t.Errorf("issue: %q %q %v", s, d, err)
	}
	if st, err := tr.Status(ctx, "PROJ-1"); err != nil || st != "In Progress" {
		t.Errorf("status: %q %v", st, err)
	}
	if moved, err := tr.Transition(ctx, "PROJ-1", "Done", "Fixed"); err != nil || !moved {
		t.Errorf("transition: %v %v", moved, err)
	}
	if in, _ := os.ReadFile(stdin); !strings.Contains(string(in), `"resolution":"Fixed"`) {
		t.Errorf("transition without resolution: %s", in)
	}
	if d, err := CommandCILog(Command{argv})(ctx, "https://ci/b/1"); err != nil || d != "Step 2: exit 1" {
		t.Errorf("ci_log: %q %v", d, err)
	}
}

// Exit code 3 is a partial answer: found facts apply and the error stays visible.
func TestCommandAdapterPartial(t *testing.T) {
	argv, _ := script(t, `echo '[{"sub": "a", "repo": "team/svc", "number": 12, "url": "u", "state": "open", "ci": "ok"}]'; echo 'Jira: Request limit exceeded' >&2; exit 3`)
	got, err := CommandPRs{Command{argv}}.Find(context.Background(), target)
	if len(got) != 1 || err == nil || !strings.Contains(err.Error(), "Request limit") {
		t.Fatalf("partial answer: %+v %v", got, err)
	}
}

// An adapter written for v0.1.5 still reports automated review findings as ai_findings.
func TestCommandPRsOldFindings(t *testing.T) {
	argv, _ := script(t, `echo '[{"sub": "a", "repo": "team/svc", "number": 12, "url": "u", "state": "open", "ci": "ok", "ai_findings": 3},
		{"repo": "team/svc", "number": 13, "url": "u2", "state": "open", "ci": "ok", "auto_review_findings": 2}]'`)
	got, err := CommandPRs{Command{argv}}.Find(context.Background(), target)
	if err != nil || len(got) != 2 || got[0].AutoReviewFindings != 3 || got[1].AutoReviewFindings != 2 || got[0].Source != "adapter" {
		t.Fatalf("%+v %v", got, err)
	}
}

// A signal answer: a fact passes, one outside the contract is rejected before it can move a subtask.
func TestCommandSignals(t *testing.T) {
	argv, _ := script(t, `echo '[{"sub": "a", "name": "legal_approved", "done": true, "text": "approved"}]'`)
	got, err := CommandSignals{Command{argv}}.Find(context.Background(), target)
	if err != nil || len(got) != 1 || !got[0].Done || got[0].Name != "legal_approved" {
		t.Fatalf("signal fact: %+v %v", got, err)
	}
	for name, c := range map[string]struct{ body, want string }{
		"no name":         {`echo '[{"sub": "a", "done": true}]'`, "without name"},
		"done and failed": {`echo '[{"sub": "a", "name": "x", "done": true, "failed": true}]'`, "exactly one"},
		"neither":         {`echo '[{"sub": "a", "name": "x"}]'`, "exactly one"},
		"foreign subtask": {`echo '[{"sub": "z", "name": "x", "done": true}]'`, `no subtask "z"`},
	} {
		argv, _ := script(t, c.body)
		if _, err := (CommandSignals{Command{argv}}).Find(context.Background(), target); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: expected %q, got %v", name, c.want, err)
		}
	}
}
