package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"go.asvdev.tech/herdr-tq/internal/app"
)

func setup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	isolate(t, dir)
	t.Setenv("TQ_HOME", dir)
	t.Setenv("TQ_CONFIG", filepath.Join(dir, "config.toml"))
	t.Setenv("TQ_ACTOR", "")
	var out, errb bytes.Buffer
	fixture, _ := filepath.Abs(filepath.Join("..", "app", "testdata", "config.toml"))
	if code := Run(context.Background(), []string{"init", "--from", fixture}, &out, &errb); code != 0 {
		t.Fatalf("tq init: %s", errb.String())
	}
	return dir
}

func run(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb)
	return out.String() + errb.String(), code
}

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, code := run(t, args...)
	if code != 0 {
		t.Fatalf("tq %s: exit code %d\n%s", strings.Join(args, " "), code, out)
	}
	return out
}

func show(t *testing.T, ref string) app.TaskView {
	t.Helper()
	var v app.TaskView
	if err := json.Unmarshal([]byte(mustRun(t, "show", ref, "--json")), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTaskLifecycle(t *testing.T) {
	dir := setup(t)

	out := mustRun(t, "new", "Support X", "--ticket", "proj-500")
	if !strings.Contains(out, "PROJ-500 created") {
		t.Fatalf("new: %s", out)
	}
	if out := mustRun(t, "new", "--ticket", "PROJ-500", "Another title"); !strings.Contains(out, "already exists") {
		t.Fatalf("repeated new: %s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "changed")); err != nil {
		t.Fatalf("marker file not created: %v", err)
	}

	mustRun(t, "sub", "add", "PROJ-500", "a", "backend:", "API", "--repo", clone(t))
	mustRun(t, "sub", "add", "PROJ-500", "b", "frontend: client", "--after", "a:observation", "--skip", "research", "--repo", clone(t))
	mustRun(t, "check", "add", "PROJ-500", "update the docs")

	v := show(t, "PROJ-500")
	if v.Status != "backlog" || v.Labels.Total != 2 || len(v.Labels.Remaining) != 3 || v.Labels.Closable {
		t.Fatalf("after creation: %+v", v)
	}
	if b := v.Subtasks[1]; !b.StartBlocked || b.Deps[0].Until != "Observation" || b.Skipped[0] != "Research" {
		t.Fatalf("subtask b: %+v", b)
	}

	if _, code := run(t, "move", "PROJ-500/b", "Dev"); code != 3 {
		t.Fatalf("start against a dependency without a reason: exit code %d", code)
	}
	out = mustRun(t, "move", "PROJ-500/a", "dev")
	if !strings.Contains(out, "Todo → Dev") || !strings.Contains(out, "taken into work") {
		t.Fatalf("move a: %s", out)
	}
	if v := show(t, "1"); v.Status != "in_progress" {
		t.Fatalf("task did not start: %s", v.Status)
	}
	mustRun(t, "move", "PROJ-500/a", "Observation")
	if v := show(t, "PROJ-500"); !v.Subtasks[1].Deps[0].Satisfied || v.Subtasks[1].StartBlocked {
		t.Fatalf("dependency not satisfied: %+v", v.Subtasks[1])
	}
	mustRun(t, "move", "PROJ-500/b", "Dev")
	mustRun(t, "move", "PROJ-500/a", "Done")

	var errOut map[string]map[string]any
	raw, code := run(t, "close", "PROJ-500", "--json")
	if code != 3 || json.Unmarshal([]byte(raw), &errOut) != nil || errOut["error"]["code"] != "needs_reason" {
		t.Fatalf("close with remaining work: exit code %d, %s", code, raw)
	}

	mustRun(t, "check", "done", "PROJ-500", "1")
	mustRun(t, "move", "PROJ-500/b", "Done")
	if v := show(t, "PROJ-500"); !v.Labels.Closable || len(v.Labels.Remaining) != 0 {
		t.Fatalf("expected \"can be closed\": %+v", v.Labels)
	}
	mustRun(t, "close", "PROJ-500")
	if v := show(t, "L-1"); v.Status != "done" {
		t.Fatalf("not closed: %s", v.Status)
	}
	if _, code := run(t, "move", "PROJ-500/b", "Dev"); code != 2 {
		t.Fatalf("move in a closed task: exit code %d", code)
	}
	if out := mustRun(t, "list"); strings.Contains(out, "PROJ-500") {
		t.Fatalf("closed task listed without --all: %s", out)
	}

	log := mustRun(t, "log", "PROJ-500")
	for _, want := range []string{"task.created", "sub.moved", "task.started", "task.closed"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %s in the log", want)
		}
	}
}

func TestPauseAndPromote(t *testing.T) {
	setup(t)
	mustRun(t, "new", "Personal matter")
	mustRun(t, "new", "Personal matter")
	var tasks []app.TaskView
	if err := json.Unmarshal([]byte(mustRun(t, "list", "--json")), &tasks); err != nil || len(tasks) != 1 {
		t.Fatalf("repeated new without a ticket created a duplicate: %d", len(tasks))
	}

	mustRun(t, "pause", "L-1", "--until", "3d", "--reason", "waiting for an answer")
	if v := show(t, "L-1"); !v.Labels.Paused || v.PauseReason != "waiting for an answer" {
		t.Fatalf("pause: %+v", v)
	}
	mustRun(t, "unpause", "L-1")
	if v := show(t, "L-1"); v.Labels.Paused {
		t.Fatal("pause not lifted")
	}

	mustRun(t, "check", "add", "L-1", "agree with security")
	mustRun(t, "check", "promote", "L-1", "1", "ib", "--route", "quick", "--repo", clone(t))
	v := show(t, "L-1")
	if len(v.Subtasks) != 1 || v.Subtasks[0].Route != "quick" || v.Checklist[0].PromotedTo != "ib" {
		t.Fatalf("promote: %+v", v)
	}
	if _, code := run(t, "check", "done", "L-1", "1"); code != 2 {
		t.Fatalf("checking a promoted item: exit code %d", code)
	}
}

func TestErrors(t *testing.T) {
	setup(t)
	mustRun(t, "new", "X", "--ticket", "PROJ-1", "--profile", "personal")
	mustRun(t, "sub", "add", "PROJ-1", "a", "A", "--repo", clone(t))
	mustRun(t, "sub", "add", "PROJ-1", "b", "B", "--after", "a", "--repo", clone(t))

	// The board relies on the exit code, error.code in JSON and the message; needs_reason also has violations.
	cases := []struct {
		args      []string
		exit      int
		code, msg string
		violation string
	}{
		{[]string{"show", "PROJ-404"}, 4, "not_found", "PROJ-404", ""},
		{[]string{"show"}, 2, "usage", "tq show <task>", ""},
		{[]string{"frobnicate"}, 2, "usage", "no such command", ""},
		{[]string{"new", "--ticket", "not-a-key"}, 2, "usage", "ticket key", ""},
		{[]string{"sub", "add", "PROJ-1", "Bad Suffix", "t"}, 2, "usage", "suffix", ""},
		{[]string{"sub", "add", "PROJ-1", "a", "another title"}, 2, "usage", "with another title", ""},
		{[]string{"sub", "add", "PROJ-1", "c", "C", "--skip", "Dev"}, 2, "usage", "cannot be skipped", ""},
		{[]string{"sub", "add", "PROJ-1", "d", "D"}, 2, "usage", "works with code", ""},
		{[]string{"sub", "add", "PROJ-1", "d", "D", "--repo", "/no/such/clone"}, 2, "usage", "not a git repository", ""},
		{[]string{"check", "promote", "PROJ-1", "1", "d", "--repo", "/no/such/clone"}, 2, "usage", "not a git repository", ""},
		{[]string{"sub", "update", "PROJ-1/a", "--after", "b"}, 2, "usage", "cycle", ""},
		{[]string{"sub", "update", "PROJ-1/a", "--after", "a"}, 2, "usage", "on itself", ""},
		{[]string{"move", "PROJ-1", "Dev"}, 2, "usage", "<task>/<suffix>", ""},
		{[]string{"move", "PROJ-1/a", "Nowhere"}, 2, "rejected", "no such stage in the route", ""},
		{[]string{"move", "PROJ-1/a", "Todo"}, 2, "rejected", "already in this stage", ""},
		{[]string{"pause", "PROJ-1", "--until", "yesterday"}, 2, "usage", "--until", ""},
		{[]string{"move", "PROJ-1/b", "Dev"}, 3, "needs_reason", "waiting for subtasks", "dep"},
		{[]string{"close", "PROJ-1"}, 3, "needs_reason", "remaining", "not_closable"},
		{[]string{"session", "PROJ-1"}, 1, "error", errOffline.Error(), ""},
	}
	for _, c := range cases {
		out, exit := run(t, append(c.args, "--json")...)
		var resp struct {
			Error struct {
				Code, Message string
				Violations    []struct{ Code string }
			}
		}
		err := json.Unmarshal([]byte(out), &resp)
		e := resp.Error
		if err != nil || exit != c.exit || e.Code != c.code || !strings.Contains(e.Message, c.msg) ||
			(c.violation != "") != (len(e.Violations) > 0) || (c.violation != "" && e.Violations[0].Code != c.violation) {
			t.Errorf("tq %s: expected %d %s %q %s, got %d\n%s", strings.Join(c.args, " "), c.exit, c.code, c.msg, c.violation, exit, out)
		}
	}
	if _, exit := run(t, "show", "PROJ-404"); exit != 4 {
		t.Errorf("without --json the exit code is the same: %d", exit)
	}
	if out := mustRun(t, "sub", "add", "PROJ-1", "a", "A"); !strings.Contains(out, "already exists") {
		t.Errorf("repeated sub add: %s", out)
	}
}

func TestBoardJSON(t *testing.T) {
	setup(t)
	mustRun(t, "new", "First", "--ticket", "PROJ-1")
	mustRun(t, "new", "Second", "--ticket", "PROJ-2")
	mustRun(t, "sub", "add", "PROJ-2", "a", "A", "--repo", clone(t))
	mustRun(t, "move", "PROJ-2/a", "Done")

	var b app.BoardView
	if err := json.Unmarshal([]byte(mustRun(t, "board")), &b); err != nil {
		t.Fatal(err)
	}
	if len(b.Tasks) != 2 || b.Tasks[0].Key != "PROJ-2" || !b.Tasks[0].Labels.Closable {
		t.Fatalf("sorting: \"can be closed\" first; got %+v", b.Tasks)
	}
	if len(b.Columns) == 0 || b.Columns[0] != "Todo" || len(b.Routes["feature-service"]) != 10 {
		t.Fatalf("columns and routes: %v", b.Columns)
	}
}

func addRequest(t *testing.T, dir, task, sub string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "tq.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO requests (task_id, sub_id, kind, text, created_at)
		SELECT t.id, s.id, 'comments', 'comments', '2026-12-03T10:00:00Z'
		FROM tasks t JOIN subtasks s ON s.task_id = t.id WHERE t.ticket = ? AND s.suffix = ?`, task, sub)
	if err != nil {
		t.Fatal(err)
	}
}

func TestRequests(t *testing.T) {
	dir := setup(t)
	mustRun(t, "new", "X", "--ticket", "PROJ-1", "--profile", "personal")
	mustRun(t, "sub", "add", "PROJ-1", "a", "A", "--repo", clone(t))
	mustRun(t, "sub", "add", "PROJ-1", "b", "B", "--repo", clone(t))
	mustRun(t, "move", "PROJ-1/a", "Review", "--reason", "PR elsewhere")
	mustRun(t, "move", "PROJ-1/b", "Review", "--reason", "PR elsewhere")

	addRequest(t, dir, "PROJ-1", "a")
	v := show(t, "PROJ-1")
	if !v.Labels.NeedsMe || !v.Subtasks[0].NeedsMe || len(v.Requests) != 1 {
		t.Fatalf("request not visible: %+v", v.Requests)
	}
	mustRun(t, "move", "PROJ-1/a", "Merged")
	if v := show(t, "PROJ-1"); v.Labels.NeedsMe || len(v.Requests) != 0 {
		t.Fatalf("request not dropped on leaving the stage: %+v", v.Requests)
	}

	addRequest(t, dir, "PROJ-1", "b")
	id := show(t, "PROJ-1").Requests[0].ID
	mustRun(t, "resolve", fmt.Sprint(id), "--answer", "answered in the PR")
	if v := show(t, "PROJ-1"); v.Labels.NeedsMe || v.Subtasks[1].Stage != "Review" {
		t.Fatalf("resolve: %+v", v)
	}
	if _, code := run(t, "resolve", "999"); code != 4 {
		t.Fatalf("missing request: exit code %d", code)
	}
}

func TestVerify(t *testing.T) {
	setup(t)
	mustRun(t, "new", "X", "--ticket", "PROJ-1", "--profile", "personal")
	mustRun(t, "sub", "add", "PROJ-1", "a", "A", "--repo", clone(t))
	mustRun(t, "sub", "add", "PROJ-1", "q", "Q", "--route", "quick", "--repo", clone(t))

	v := show(t, "PROJ-1")
	if a := v.Subtasks[0]; a.CheckTemplate != "service" || !strings.Contains(a.CheckText, "error rate") {
		t.Fatalf("default check not applied: %+v", a)
	}
	if q := v.Subtasks[1]; q.CheckText != "" {
		t.Fatalf("a route without observation must have no check: %+v", q)
	}

	mustRun(t, "sub", "update", "PROJ-1/a", "--check-text", "watching alerts only")
	if a := show(t, "PROJ-1").Subtasks[0]; a.CheckTemplate != "" || a.CheckText != "watching alerts only" {
		t.Fatalf("custom text: %+v", a)
	}
	mustRun(t, "sub", "update", "PROJ-1/a", "--check-template", "manual")
	if a := show(t, "PROJ-1").Subtasks[0]; a.CheckTemplate != "manual" {
		t.Fatalf("template: %+v", a)
	}
	for _, args := range [][]string{{"sub", "update", "PROJ-1/a", "--check-template", "nope"}, {"sub", "update", "PROJ-1/a"}} {
		if _, code := run(t, args...); code != 2 {
			t.Errorf("tq %s: exit code %d", strings.Join(args, " "), code)
		}
	}

	mustRun(t, "sub", "update", "PROJ-1/a", "--check-text", "")
	mustRun(t, "move", "PROJ-1/a", "Merged")
	if _, code := run(t, "move", "PROJ-1/a", "Observation"); code != 3 {
		t.Fatalf("observation without a check: exit code %d", code)
	}

	var b app.BoardView
	if err := json.Unmarshal([]byte(mustRun(t, "board")), &b); err != nil || b.Checks["service"].Title == "" {
		t.Fatalf("checks in the board JSON: %v %+v", err, b.Checks)
	}
}

func TestNoConfig(t *testing.T) {
	dir := t.TempDir()
	isolate(t, dir)
	t.Setenv("TQ_HOME", dir)
	t.Setenv("TQ_CONFIG", filepath.Join(dir, "none.toml"))
	if out, code := run(t, "list"); code != 1 || !strings.Contains(out, "tq init") {
		t.Fatalf("without a config: exit code %d, %s", code, out)
	}
}

func TestSubUpdateCombinesFlags(t *testing.T) {
	setup(t)
	mustRun(t, "new", "X", "--ticket", "PROJ-9", "--profile", "personal")
	mustRun(t, "sub", "add", "PROJ-9", "a", "A", "--repo", clone(t))
	mustRun(t, "sub", "add", "PROJ-9", "b", "B", "--repo", clone(t))
	mustRun(t, "sub", "update", "PROJ-9/b", "--title", "Bee", "--note", "decided so", "--order", "1", "--after", "a")
	v := show(t, "PROJ-9")
	b := v.Subtasks[0]
	if b.Suffix != "b" || b.Order != 1 || b.Title != "Bee" || b.Note != "decided so" || len(b.Deps) != 1 {
		t.Fatalf("subtask after update: %+v", b)
	}
}

func TestOpenArgs(t *testing.T) {
	for arg, want := range map[string]bool{"PROJ-500/a": true, "L-12/gw-csi": true, "12/a": true, "internal/app.go": false, "docs/x": false} {
		if subRefRe.MatchString(arg) != want {
			t.Errorf("%s: subtask reference — %v", arg, !want)
		}
	}
	for arg, want := range map[string]struct {
		f string
		n int
	}{"a.go:12": {"a.go", 12}, "a.go": {"a.go", 0}, "c:/x.go": {"c:/x.go", 0}} {
		if f, n := fileLine(arg); f != want.f || n != want.n {
			t.Errorf("%s: %s %d", arg, f, n)
		}
	}
}

// watch start puts a plist into ~/Library/LaunchAgents and restarts the launchd agent; stop removes both.
func TestWatchStartStop(t *testing.T) {
	dir := setup(t)
	onOS(t, "darwin")
	launchctlCalls = nil
	mustRun(t, "watch", "start")
	plist := filepath.Join(dir, "Library", "LaunchAgents", launchdLabel+".plist")
	if raw, err := os.ReadFile(plist); err != nil || !strings.Contains(string(raw), "<string>tick</string>") {
		t.Fatalf("plist: %v\n%s", err, raw)
	}
	if len(launchctlCalls) != 2 || launchctlCalls[0][0] != "bootout" || launchctlCalls[1][0] != "bootstrap" || launchctlCalls[1][2] != plist {
		t.Fatalf("start: launchctl %v", launchctlCalls)
	}
	mustRun(t, "watch", "stop")
	if _, err := os.Stat(plist); !os.IsNotExist(err) || launchctlCalls[2][0] != "bootout" {
		t.Fatalf("stop: plist %v, launchctl %v", err, launchctlCalls)
	}
}

// On Linux the same is a systemd user timer with its oneshot service in ~/.config/systemd/user.
func TestWatchStartStopSystemd(t *testing.T) {
	dir := setup(t)
	onOS(t, "linux")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	systemctlCalls = nil
	mustRun(t, "watch", "start")
	units := filepath.Join(dir, ".config", "systemd", "user")
	service, _ := os.ReadFile(filepath.Join(units, "tq-watch.service"))
	timer, _ := os.ReadFile(filepath.Join(units, "tq-watch.timer"))
	if !strings.Contains(string(service), `watch tick`) || !strings.Contains(string(service), `Environment="PATH=`) ||
		!strings.Contains(string(timer), "OnUnitActiveSec=60s") {
		t.Fatalf("units:\n%s\n%s", service, timer)
	}
	if got := fmt.Sprint(systemctlCalls); got != "[[daemon-reload] [enable tq-watch.timer] [restart tq-watch.timer]]" {
		t.Fatalf("start: systemctl %s", got)
	}
	if out := mustRun(t, "watch", "status"); !strings.Contains(out, "watcher enabled") {
		t.Fatalf("status: %s", out)
	}
	mustRun(t, "watch", "stop")
	if _, err := os.Stat(filepath.Join(units, "tq-watch.timer")); !os.IsNotExist(err) {
		t.Fatalf("stop left the timer: %v", err)
	}
	if got := fmt.Sprint(systemctlCalls[3:]); got != "[[disable --now tq-watch.timer] [daemon-reload]]" {
		t.Fatalf("stop: systemctl %s", got)
	}
}

func TestSystemdQuote(t *testing.T) {
	if got := systemdQuote(`PATH=/a b:/c"d:50%`); got != `"PATH=/a b:/c\"d:50%%"` {
		t.Fatal(got)
	}
}

var update = flag.Bool("update", false, "rewrite the goldens in testdata")

// Text output of list and show matches testdata/*.golden so render.go changes do not slip by.
// For a deliberate change: go test ./internal/cli -run TestTextOutput -update.
func TestTextOutput(t *testing.T) {
	setup(t)
	mustRun(t, "new", "Support X", "--ticket", "PROJ-1", "--profile", "work")
	mustRun(t, "start", "PROJ-1")
	mustRun(t, "sub", "add", "PROJ-1", "a", "API", "--route", "quick", "--note", "build the API", "--repo", clone(t))
	mustRun(t, "sub", "add", "PROJ-1", "b", "UI", "--route", "quick", "--after", "a", "--repo", clone(t))
	mustRun(t, "check", "add", "PROJ-1", "post to the channel")
	mustRun(t, "new", "Local")
	for name, args := range map[string][]string{"list": {"list"}, "show": {"show", "PROJ-1"}} {
		got := mustRun(t, args...)
		golden := filepath.Join("testdata", name+".golden")
		if *update {
			os.MkdirAll("testdata", 0o755)
			if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%v — create it: go test ./internal/cli -run TestTextOutput -update", err)
		}
		if got != string(want) {
			t.Errorf("tq %s differs from %s:\n%s", name, golden, got)
		}
	}
}

// clone is a folder that passes for a local clone: tq checks only that it has .git.
func clone(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}
