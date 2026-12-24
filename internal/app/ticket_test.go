package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

func TestTicketFollowsStartAndClose(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	var moved []string
	fail := false
	a.Runtime = &Runtime{TicketMove: func(_ context.Context, key, tr, res string) (bool, error) {
		if fail {
			return false, errors.New("no transition")
		}
		moved = append(moved, key+":"+tr+":"+res)
		return true, nil
	}}
	must(a.NewTask(ctx, "X", "PROJ-20", "work"))(t)
	must(a.StartTask(ctx, "PROJ-20"))(t)
	must(a.CloseTask(ctx, "PROJ-20", "done"))(t)
	if len(moved) != 2 || moved[0] != "PROJ-20:In Progress:Done" || moved[1] != "PROJ-20:Done:Done" {
		t.Fatalf("transitions: %v", moved)
	}

	fail = true
	must(a.NewTask(ctx, "Y", "PROJ-21", "work"))(t)
	v := must(a.StartTask(ctx, "PROJ-21"))(t)
	if v.Status != "in_progress" || len(v.Requests) != 1 || v.Requests[0].Kind != "ticket" {
		t.Fatalf("a tracker failure does not undo my action but calls me: %+v", v)
	}

	must(a.NewTask(ctx, "Z", "PROJ-22", "personal"))(t)
	moved = nil
	fail = false
	must(a.StartTask(ctx, "PROJ-22"))(t)
	if len(moved) != 0 {
		t.Fatalf("a profile without transitions leaves the tracker alone: %v", moved)
	}
}

func TestRemindRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-23", ""))(t)
	must(a.AddSub(ctx, "PROJ-23", SubSpec{Suffix: "a", Title: "A", Repo: gitRepo(t)}))(t)
	must(a.MoveSub(ctx, "PROJ-23", "a", "Merged", "test"))(t)
	if err := a.RemindRelease(ctx, time.Hour); err != nil || len(must(a.Show(ctx, "PROJ-23"))(t).Requests) != 0 {
		t.Fatal("too early to remind")
	}
	for range 2 {
		if err := a.RemindRelease(ctx, time.Nanosecond); err != nil {
			t.Fatal(err)
		}
	}
	reqs := must(a.Show(ctx, "PROJ-23"))(t).Requests
	if len(reqs) != 1 || reqs[0].Kind != "release_late" {
		t.Fatalf("one release reminder: %+v", reqs)
	}
}

// Ticket keys of the trackers people use: Jira/Linear/YouTrack style and GitHub/GitLab issues; the branch
// name stays a valid git ref.
func TestTicketKeys(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, key := range []string{"proj-1", "ENG-42", "#17", "svc#9"} {
		c := must(h.a.NewTask(h.ctx, "X "+key, key, ""))(t)
		if want := normTicket(key); c.Task.Ticket != want {
			t.Errorf("%s: stored as %q", key, c.Task.Ticket)
		}
	}
	for _, bad := range []string{"not a key", "PROJ", "a/b#1"} {
		if _, err := h.a.NewTask(h.ctx, "Y", bad, ""); err == nil {
			t.Errorf("%q: expected a usage error", bad)
		}
	}
	for key, want := range map[string]string{"svc#9": "svc-9-a", "#17": "17-a", "PROJ-1": "PROJ-1-a"} {
		if b := branchName(store.Task{Ticket: key}, store.Subtask{Suffix: "a"}); b != want {
			t.Errorf("%s: branch %q, want %q", key, b, want)
		}
	}
	if v := h.show("ENG-42"); v.TicketURL != "https://jira.example.com/browse/ENG-42" {
		t.Errorf("ticket link from the template: %q", v.TicketURL)
	}
}

// A release that started but never rolled out (the adapter missed its failure) also reminds me.
func TestRemindRolloutLate(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.sub("PROJ-24", SubSpec{})
	s.move("Merged")
	h.release("PROJ-24", ReleaseFact{Sub: "a", Started: true, Version: "v3"})
	if st := s.view().Stage; st != "Observation" {
		t.Fatalf("a started release moves to Observation: %s", st)
	}
	must0(h.a.RemindRelease(h.ctx, time.Nanosecond))(t)
	if k := h.requests("PROJ-24"); !slices.Contains(k, string(model.ReqReleaseLate)) {
		t.Fatalf("a rollout that never finished reminds me: %v", k)
	}
	h.release("PROJ-24", ReleaseFact{Sub: "a", Started: true, Deployed: true, Version: "v3", DeployedAt: time.Now()})
	before := len(h.requests("PROJ-24"))
	must0(h.a.RemindRelease(h.ctx, time.Nanosecond))(t)
	if len(h.requests("PROJ-24")) != before {
		t.Fatal("no reminder once it rolled out")
	}
}
