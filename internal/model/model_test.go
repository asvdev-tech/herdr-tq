package model

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

func testRoutes() map[string]Route {
	return map[string]Route{
		"feature": {
			{Name: "Todo", Handler: HandlerHuman},
			{Name: "Research", Handler: HandlerAgent, Optional: true},
			{Name: "Dev", Handler: HandlerAgent},
			{Name: "Review", Handler: HandlerWatch, Until: "prs_merged"},
			{Name: "Merged", Handler: HandlerWatch, Until: "release_started"},
			{Name: "Observation", Handler: HandlerAgent, Background: true, Requires: RequiresCheck, StartAfter: "release_deployed"},
			{Name: "Done", Handler: HandlerTerminal},
		},
		"approval": {
			{Name: "Todo", Handler: HandlerHuman},
			{Name: "Waiting", Handler: HandlerHuman},
			{Name: "Done", Handler: HandlerTerminal},
		},
		"quick": {
			{Name: "Todo", Handler: HandlerHuman},
			{Name: "Dev", Handler: HandlerAgent},
			{Name: "Review", Handler: HandlerWatch, Until: "prs_merged"},
			{Name: "Done", Handler: HandlerTerminal},
		},
	}
}

func TestDefaultRoutesValid(t *testing.T) {
	for name, r := range testRoutes() {
		if err := r.Validate(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRouteValidate(t *testing.T) {
	cases := map[string]Route{
		"short":            {{Name: "Done", Handler: HandlerTerminal}},
		"no terminal":      {{Name: "Todo", Handler: HandlerHuman}, {Name: "Dev", Handler: HandlerAgent}},
		"terminal inside":  {{Name: "Done", Handler: HandlerTerminal}, {Name: "X", Handler: HandlerTerminal}},
		"dup":              {{Name: "A", Handler: HandlerHuman}, {Name: "A", Handler: HandlerHuman}, {Name: "D", Handler: HandlerTerminal}},
		"bad handler":      {{Name: "A", Handler: "robot"}, {Name: "D", Handler: HandlerTerminal}},
		"optional first":   {{Name: "A", Handler: HandlerHuman, Optional: true}, {Name: "D", Handler: HandlerTerminal}},
		"bad requires":     {{Name: "A", Handler: HandlerHuman, Requires: "magic"}, {Name: "D", Handler: HandlerTerminal}},
		"stage without id": {{Handler: HandlerHuman}, {Name: "D", Handler: HandlerTerminal}},
		"on_ci without wake": {{Name: "Dev", Handler: HandlerAgent}, {Name: "Review", Handler: HandlerWatch, Until: UntilPRsMerged, OnCI: "tq-ci"},
			{Name: "D", Handler: HandlerTerminal}},
	}
	for name, r := range cases {
		if err := r.Validate(name); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestRouteNext(t *testing.T) {
	r := testRoutes()["feature"]
	cases := []struct {
		cur, want string
		skip      []string
		ok        bool
	}{
		{"Todo", "Research", nil, true},
		{"Todo", "Dev", []string{"Research"}, true},
		{"Observation", "Done", nil, true},
		{"Done", "", nil, false},
		{"Nope", "", nil, false},
	}
	for _, c := range cases {
		got, ok := r.Next(c.cur, c.skip)
		if ok != c.ok || got.Name != c.want {
			t.Errorf("Next(%s, %v) = %s, %v; want %s, %v", c.cur, c.skip, got.Name, ok, c.want, c.ok)
		}
	}
}

func TestStageColumns(t *testing.T) {
	cols := StageColumns(testRoutes(), []string{"feature"})
	want := []string{"Todo", "Research", "Dev", "Review", "Merged", "Observation", "Waiting", "Done"}
	if !slices.Equal(cols, want) {
		t.Errorf("columns %v; want %v", cols, want)
	}
}

func TestPlanMove(t *testing.T) {
	r := testRoutes()["feature"]
	unmet := Dep{On: "a", Until: "Observation", OnRoute: r, OnStage: "Review", OnStatus: SubActive}
	met := Dep{On: "a", Until: "Observation", OnRoute: r, OnStage: "Observation", OnStatus: SubActive}

	cases := []struct {
		name       string
		sub        Sub
		deps       []Dep
		target     string
		reason     string
		wantErr    error
		needReason bool
		want       MoveResult
	}{
		{name: "to Dev waits for agent confirmation", sub: Sub{Stage: "Todo", Status: SubActive}, target: "Dev",
			want: MoveResult{Stage: "Dev", Phase: PhaseReady, Status: SubActive, Effects: []Effect{EffectStartAgent}}},
		{name: "to Review without PR", sub: Sub{Stage: "Dev", Status: SubActive}, target: "Review", needReason: true},
		{name: "to Review waits for merge", sub: Sub{Stage: "Dev", Status: SubActive, HasPR: true}, target: "Review",
			want: MoveResult{Stage: "Review", Phase: PhaseWaiting, Status: SubActive}},
		{name: "same stage", sub: Sub{Stage: "Dev", Status: SubActive}, target: "Dev", wantErr: ErrSameStage},
		{name: "foreign stage", sub: Sub{Stage: "Dev", Status: SubActive}, target: "Waiting", wantErr: ErrUnknownStage},
		{name: "cancelled", sub: Sub{Stage: "Dev", Status: SubCancelled}, target: "Review", wantErr: ErrCancelled},
		{name: "start against dependency without reason", sub: Sub{Stage: "Todo", Status: SubActive}, deps: []Dep{unmet}, target: "Dev", needReason: true},
		{name: "start against dependency with reason", sub: Sub{Stage: "Todo", Status: SubActive}, deps: []Dep{unmet}, target: "Dev", reason: "urgent",
			want: MoveResult{Stage: "Dev", Phase: PhaseReady, Status: SubActive,
				Violations: []Violation{{"dep", "waiting for subtasks: a until Observation", []string{"a until Observation"}}}, Effects: []Effect{EffectStartAgent}}},
		{name: "dependency met", sub: Sub{Stage: "Todo", Status: SubActive}, deps: []Dep{met}, target: "Dev",
			want: MoveResult{Stage: "Dev", Phase: PhaseReady, Status: SubActive, Effects: []Effect{EffectStartAgent}}},
		{name: "dependency does not hold after start", sub: Sub{Stage: "Dev", Status: SubActive, HasPR: true}, deps: []Dep{unmet}, target: "Review",
			want: MoveResult{Stage: "Review", Phase: PhaseWaiting, Status: SubActive}},
		{name: "to Observation without check", sub: Sub{Stage: "Merged", Status: SubActive}, target: "Observation", needReason: true},
		{name: "to Observation waits for rollout without starting agent", sub: Sub{Stage: "Merged", Status: SubActive, HasCheck: true}, target: "Observation",
			want: MoveResult{Stage: "Observation", Phase: PhaseWaiting, Status: SubActive}},
		{name: "to Done closes subtask", sub: Sub{Stage: "Review", Status: SubActive}, target: "Done",
			want: MoveResult{Stage: "Done", Phase: PhaseIdle, Status: SubDone}},
		{name: "back from Done reopens", sub: Sub{Stage: "Done", Status: SubDone}, target: "Review",
			want: MoveResult{Stage: "Review", Phase: PhaseWaiting, Status: SubActive}},
		{name: "back from running agent", sub: Sub{Stage: "Dev", Phase: PhaseRunning, Status: SubActive, HasActiveRun: true}, target: "Todo",
			want: MoveResult{Stage: "Todo", Phase: PhaseIdle, Status: SubActive, Effects: []Effect{EffectStopRun}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := PlanMove(r, c.sub, c.deps, c.target, c.reason)
			var nr *NeedsReasonError
			switch {
			case c.wantErr != nil:
				if !errors.Is(err, c.wantErr) {
					t.Fatalf("error %v; want %v", err, c.wantErr)
				}
			case c.needReason:
				if !errors.As(err, &nr) {
					t.Fatalf("error %v; want NeedsReasonError", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if got.Stage != c.want.Stage || got.Phase != c.want.Phase || got.Status != c.want.Status ||
					!slices.Equal(got.Effects, c.want.Effects) || !reflect.DeepEqual(got.Violations, c.want.Violations) {
					t.Errorf("got %+v; want %+v", got, c.want)
				}
			}
		})
	}
}

func TestDepSatisfied(t *testing.T) {
	r := testRoutes()["feature"]
	cases := []struct {
		dep  Dep
		want bool
	}{
		{Dep{Until: "Observation", OnRoute: r, OnStage: "Merged", OnStatus: SubActive}, false},
		{Dep{Until: "Observation", OnRoute: r, OnStage: "Observation", OnStatus: SubActive}, true},
		{Dep{Until: "Observation", OnRoute: r, OnStage: "Todo", OnStatus: SubCancelled}, true},
		{Dep{Until: "Observation", OnRoute: testRoutes()["quick"], OnStage: "Review", OnStatus: SubActive}, false},
		{Dep{Until: "Observation", OnRoute: testRoutes()["quick"], OnStage: "Done", OnStatus: SubDone}, true},
	}
	for i, c := range cases {
		if got := c.dep.Satisfied(); got != c.want {
			t.Errorf("%d: %v; want %v", i, got, c.want)
		}
	}
}

func TestComputeLabels(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	week := 7 * 24 * time.Hour
	later := now.Add(24 * time.Hour)
	inProgress := TaskState{Status: TaskInProgress, LastActivity: now.Add(-time.Hour)}
	old := TaskState{Status: TaskInProgress, LastActivity: now.Add(-week)}

	cases := []struct {
		name string
		in   LabelInput
		want Labels
	}{
		{name: "all done", in: LabelInput{Task: inProgress,
			Subs: []SubSummary{{"a", "Done", SubDone}, {"b", "Todo", SubCancelled}}, Checklist: []ChecklistItem{{Text: "docs", Done: true}}},
			want: Labels{Closable: true, Done: 1, Total: 1, Remaining: []string{}}},
		{name: "subtask and item left", in: LabelInput{Task: inProgress,
			Subs: []SubSummary{{"a", "Done", SubDone}, {"b", "Review", SubActive}}, Checklist: []ChecklistItem{{Text: "docs"}, {Text: "x", PromotedTo: "c"}}},
			want: Labels{Done: 1, Total: 2, Remaining: []string{"b: Review", "item: docs"}}},
		{name: "open PR blocks closing", in: LabelInput{Task: inProgress,
			Subs: []SubSummary{{"a", "Done", SubDone}}, OpenPRs: []OpenPR{{Repo: "svc", Number: 9}}},
			want: Labels{Done: 1, Total: 1, Remaining: []string{"PR svc#9 is open (not assigned)"}}},
		{name: "empty task is not closable by itself", in: LabelInput{Task: inProgress},
			want: Labels{Remaining: []string{}}},
		{name: "stale", in: LabelInput{Task: old, Subs: []SubSummary{{"a", "Dev", SubActive}}},
			want: Labels{Stale: true, Total: 1, Remaining: []string{"a: Dev"}}},
		{name: "paused is not stale", in: LabelInput{Task: TaskState{Status: TaskInProgress, LastActivity: now.Add(-week), PausedUntil: &later}},
			want: Labels{Paused: true, Remaining: []string{}}},
		{name: "backlog is never stale", in: LabelInput{Task: TaskState{Status: TaskBacklog, LastActivity: now.Add(-week)}},
			want: Labels{Remaining: []string{}}},
		{name: "needs me", in: LabelInput{Task: inProgress, OpenRequests: 2},
			want: Labels{NeedsMe: true, Remaining: []string{}}},
		{name: "closed is not closable", in: LabelInput{Task: TaskState{Status: TaskDone, LastActivity: now}, Subs: []SubSummary{{"a", "Done", SubDone}}},
			want: Labels{Done: 1, Total: 1, Remaining: []string{}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ComputeLabels(c.in, now, 5*24*time.Hour)
			if got.NeedsMe != c.want.NeedsMe || got.Stale != c.want.Stale || got.Closable != c.want.Closable ||
				got.Paused != c.want.Paused || got.Done != c.want.Done || got.Total != c.want.Total ||
				!slices.Equal(got.Remaining, c.want.Remaining) {
				t.Errorf("got %+v; want %+v", got, c.want)
			}
		})
	}
}

func TestCheckClose(t *testing.T) {
	var nr *NeedsReasonError
	if err := CheckClose(TaskInProgress, Labels{Closable: true}, ""); err != nil {
		t.Errorf("closable: %v", err)
	}
	if err := CheckClose(TaskInProgress, Labels{Remaining: []string{"a: Dev"}}, ""); !errors.As(err, &nr) {
		t.Errorf("not closable without reason: %v", err)
	}
	if err := CheckClose(TaskInProgress, Labels{Remaining: []string{"a: Dev"}}, "done by hand"); err != nil {
		t.Errorf("with reason: %v", err)
	}
	if err := CheckClose(TaskDone, Labels{Closable: true}, ""); !errors.Is(err, ErrAlreadyDone) {
		t.Errorf("already closed: %v", err)
	}
}

func TestRouteWake(t *testing.T) {
	r := Route{
		{Name: "Dev", Handler: HandlerAgent},
		{Name: "Review", Handler: HandlerWatch, Until: "prs_merged", Wake: "Dev"},
		{Name: "Done", Handler: HandlerTerminal},
	}
	if err := r.Validate("x"); err != nil {
		t.Fatalf("wake alone wakes with the default skills: %v", err)
	}
	r[1].Wake = "Nope"
	if err := r.Validate("x"); err == nil {
		t.Fatal("wake to an unknown stage is a config error")
	}
}

func TestRouteSession(t *testing.T) {
	r := Route{
		{Name: "Research", Handler: HandlerAgent},
		{Name: "Dev", Handler: HandlerAgent, Continue: "Research"},
		{Name: "Self-review", Handler: HandlerAgent, OnChanges: "Dev"},
		{Name: "Test", Handler: HandlerAgent, Continue: "Dev"},
		{Name: "Review", Handler: HandlerWatch, Wake: "Dev", OnComments: "tq-pr"},
		{Name: "Observation", Handler: HandlerAgent},
	}
	for stage, want := range map[string]string{
		"Research": "Research", "Dev": "Research", "Test": "Research", "Review": "Research",
		"Self-review": "Self-review", "Observation": "Observation",
	} {
		if got := r.Session(stage); got != want {
			t.Errorf("session of stage %s: %s, want %s", stage, got, want)
		}
	}
}

// A typo in until or start_after must not silently leave a subtask in its stage forever.
func TestValidateUntilAndStartAfter(t *testing.T) {
	bad := map[string]Route{
		"unknown until":       {{Name: "A", Handler: HandlerWatch, Until: "relase_started"}, {Name: "Done", Handler: HandlerTerminal}},
		"watch without until": {{Name: "A", Handler: HandlerWatch}, {Name: "Done", Handler: HandlerTerminal}},
		"until on agent":      {{Name: "A", Handler: HandlerAgent, Until: UntilPRsMerged}, {Name: "Done", Handler: HandlerTerminal}},
		"start_after":         {{Name: "A", Handler: HandlerAgent, StartAfter: "release_deploy"}, {Name: "Done", Handler: HandlerTerminal}},
		"push on human":       {{Name: "A", Handler: HandlerHuman, Push: true}, {Name: "Done", Handler: HandlerTerminal}},
	}
	for name, r := range bad {
		if err := r.Validate("x"); err == nil {
			t.Errorf("%s: the config must be rejected", name)
		}
	}
}

func TestParsePR(t *testing.T) {
	cases := map[string]PRRef{
		"https://stash.example.com/projects/PROJ/repos/svc/pull-requests/12": {Kind: HostBitbucket, Project: "PROJ", Repo: "svc", Number: 12},
		"https://gitlab.com/team/sub/svc/-/merge_requests/7":                 {Kind: HostGitLab, Host: "gitlab.com", Project: "team/sub", Repo: "svc", Number: 7},
		"https://git.example.com/team/svc/-/merge_requests/7/diffs":          {Kind: HostGitLab, Host: "git.example.com", Project: "team", Repo: "svc", Number: 7},
		"https://github.com/owner/repo/pull/3":                               {Kind: HostGitHub, Host: "github.com", Project: "owner", Repo: "repo", Number: 3},
	}
	for url, want := range cases {
		if got, ok := ParsePR(url); !ok || got != want {
			t.Errorf("%s: %+v", url, got)
		}
	}
	if _, ok := ParsePR("https://gitlab.com/team/svc/-/issues/7"); ok {
		t.Error("an issue is not an MR")
	}
}

// Texts kept in English in model are translated where shown, so each needs a catalog entry.
func TestModelTextsTranslated(t *testing.T) {
	ru := i18n.Keys("ru")
	texts := []string{string(ErrAlreadyDone), string(ErrUnknownStage), string(ErrSameStage), string(ErrCancelled)}
	for _, w := range Waits {
		texts = append(texts, w.Label, w.Moved, w.Late)
	}
	for _, l := range LabelTitles {
		texts = append(texts, l)
	}
	for _, s := range texts {
		if _, ok := ru[s]; s != "" && !ok {
			t.Errorf("no Russian translation: %q", s)
		}
	}
}

func TestRouteWorkdir(t *testing.T) {
	notes := Route{
		{Name: "Todo", Handler: HandlerHuman},
		{Name: "Draft", Handler: HandlerAgent, Workdir: WorkdirTask},
		{Name: "Check", Handler: HandlerAgent, Background: true},
		{Name: "Done", Handler: HandlerTerminal},
	}
	if err := notes.Validate("notes"); err != nil || notes.NeedsRepo() {
		t.Fatalf("an agent in the task folder and a background one need no repository: %v", err)
	}
	for name, r := range map[string]Route{
		"agent in a worktree": {{Name: "Dev", Handler: HandlerAgent}, {Name: "Done", Handler: HandlerTerminal}},
		"watcher":             {{Name: "Review", Handler: HandlerWatch, Until: UntilPRsMerged}, {Name: "Done", Handler: HandlerTerminal}},
	} {
		if !r.NeedsRepo() {
			t.Errorf("%s: the route works with code", name)
		}
	}
	for name, s := range map[string]Stage{
		"unknown value": {Name: "Draft", Handler: HandlerAgent, Workdir: "home"},
		"human stage":   {Name: "Draft", Handler: HandlerHuman, Workdir: WorkdirTask},
		"push":          {Name: "Draft", Handler: HandlerAgent, Workdir: WorkdirTask, Push: true},
		"other session": {Name: "Draft", Handler: HandlerAgent, Continue: "Dev"},
	} {
		r := Route{{Name: "Dev", Handler: HandlerAgent, Workdir: WorkdirTask}, s, {Name: "Done", Handler: HandlerTerminal}}
		if err := r.Validate("x"); err == nil {
			t.Errorf("%s: a config error", name)
		}
	}
}

func TestRouteSignal(t *testing.T) {
	r := Route{
		{Name: "Draft", Handler: HandlerAgent, Workdir: WorkdirTask},
		{Name: "Approval", Handler: HandlerWatch, Until: UntilSignal, Signal: "legal_approved", Wake: "Draft"},
		{Name: "Done", Handler: HandlerTerminal},
	}
	if err := r.Validate("x"); err != nil || r.NeedsRepo() {
		t.Fatalf("a signal wait is valid and needs no repository: %v", err)
	}
	for name, st := range map[string]Stage{
		"no name":         {Name: "Approval", Handler: HandlerWatch, Until: UntilSignal},
		"bad name":        {Name: "Approval", Handler: HandlerWatch, Until: UntilSignal, Signal: "Legal Approved"},
		"name without it": {Name: "Approval", Handler: HandlerWatch, Until: UntilPRsMerged, Signal: "x"},
	} {
		r[1] = st
		if err := r.Validate("x"); err == nil {
			t.Errorf("%s: a config error", name)
		}
	}
}
