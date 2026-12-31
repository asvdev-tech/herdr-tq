package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/agents"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

type PlannerStarted struct {
	Task     string `json:"task"`
	Terminal string `json:"terminal"`
	Reused   bool   `json:"reused,omitempty"` // the session is already open; switch to it
}

// plannerSkill is the task session skill, installed with tq (tq setup).
const (
	plannerSkill  = "tq/plan"
	pipelineSkill = "tq/pipeline"
)

// StartPlanner opens a session on the whole task: the profile agent with plannerSkill in the task folder,
// outside worktrees; it sees the services via sessionDirs. With pipeline the session prepares a pipeline run,
// and an open one is told so.
func (a *App) StartPlanner(ctx context.Context, taskRef string, pipeline bool) (PlannerStarted, error) {
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return PlannerStarted{}, errNoRuntime
	}
	var t store.Task
	var v TaskView
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		if t, err = tx.TaskByRef(taskRef); err != nil {
			return err
		}
		v, err = a.taskView(tx, t)
		return err
	}); err != nil {
		return PlannerStarted{}, err
	}
	pipelineAsk := i18n.T("Check task %s before a pipeline run by the skill %s: what would stop its agents, ask me about it, and start the pipeline after my \"ok\".",
		t.Key(), a.skillRef(t.Profile, pipelineSkill))
	if term := a.sessionTab(ctx, t); term != "" {
		if pipeline {
			if err := a.Runtime.Exec.Send(ctx, term, pipelineAsk); err != nil {
				return PlannerStarted{}, err
			}
		}
		return PlannerStarted{Task: t.Key(), Terminal: term, Reused: true}, nil
	}
	var b strings.Builder
	b.WriteString(i18n.T("Work by the skill %s. Task %s \"%s\": gather context, discuss the solution and plan with me, create subtasks.", a.skillRef(t.Profile, plannerSkill), t.Key(), t.Title) + "\n")
	if lang := a.cfg.AgentLanguage; lang != "" {
		b.WriteString(i18n.T("Answer in this language: %s.", lang) + "\n")
	}
	a.writeTicket(ctx, &b, t)
	if len(v.Subtasks) > 0 {
		fmt.Fprintf(&b, "\n## %s\n\n", i18n.T("Already created"))
		for _, s := range v.Subtasks {
			fmt.Fprintf(&b, "- %s: %s (%s)\n", s.Suffix, s.Title, s.Stage)
		}
	}
	if pipeline {
		b.WriteString("\n" + pipelineAsk + "\n")
	} else {
		b.WriteString("\n" + i18n.T("Propose a plan, wait for my \"ok\" and create subtasks with `tq sub add`. Do not move stages or start agents.") + "\n")
	}

	dir, err := a.taskDir(ctx, t.ID)
	if err != nil {
		return PlannerStarted{}, i18n.Errorf("task folder: %w", err)
	}
	b.WriteString("\n" + i18n.T("Working directory `%s` is the task folder: put notes, exports and other artifacts here.", dir) + "\n")
	agent := a.cfg.AgentFor(t.Profile, model.Stage{})
	extra, trusted := a.sessionDirs(ctx, t.Profile, v.Subtasks)
	argv, _ := a.launchArgv(agent, t, t.Key(), "", false, extra...)
	if agents.IsClaude(agent) {
		// tq created the task folder, and I allowed session_dirs and --trust clones myself: no trust dialog.
		for _, d := range append([]string{dir}, trusted...) {
			if err := a.trustFolder(d); err != nil {
				return PlannerStarted{}, i18n.Errorf("mark %s as trusted: %w", d, err)
			}
		}
	}
	h, err := a.Runtime.Exec.Start(ctx, agents.Spec{
		Name: i18n.T("%s · task session", t.Key()), Folder: dir, Argv: argv, Task: b.String(),
	})
	if err != nil {
		return PlannerStarted{}, err
	}
	err = a.store.Write(ctx, func(tx *store.Tx) error {
		if err := tx.SetTaskSession(t.ID, h.Terminal, h.Space); err != nil {
			return err
		}
		return tx.AddEvent(t.ID, nil, a.Actor, "planner.started", payload(map[string]any{"terminal": h.Terminal}))
	})
	return PlannerStarted{Task: t.Key(), Terminal: h.Terminal}, err
}

// sessionDirs is what else the task session gets besides its folder: the profile's session_dirs and subtask
// clones outside them; trusted are those tq marks trusted for Claude.
func (a *App) sessionDirs(ctx context.Context, profile string, subs []SubView) (dirs, trusted []string) {
	for _, d := range a.cfg.Profiles[profile].SessionDirs {
		d = config.Expand(d)
		dirs, trusted = append(dirs, d), append(trusted, d)
	}
	for _, s := range subs {
		repo := config.Expand(s.Repo)
		if repo == "" || slices.Contains(dirs, repo) || treeOf(dirs, repo) != "" {
			continue
		}
		dirs = append(dirs, repo)
		if a.repoTrusted(ctx, s.Repo) {
			trusted = append(trusted, repo)
		}
	}
	return dirs, trusted
}

// sessionTab is the open task session tab or empty. Terminal addresses get reused, so the session is
// also recognized by its workspace.
func (a *App) sessionTab(ctx context.Context, t store.Task) string {
	if t.SessionTerminal == "" || t.SessionSpace == "" {
		return ""
	}
	st, err := a.Runtime.Exec.State(ctx, t.SessionTerminal)
	if err != nil || !st.Live || st.Space != t.SessionSpace {
		return ""
	}
	return t.SessionTerminal
}

// StoppedTask is what "Close agent" did for a task.
type StoppedTask struct {
	Tabs      int      `json:"tabs"`
	Worktrees []string `json:"worktrees_removed,omitempty"`
	Kept      []string `json:"kept,omitempty"` // why nothing was touched in a subtask
}

// StopTask closes the task session and cleans up after closed subtasks, like "Close agent" on each.
// Agents of active subtasks stay: they are closed one by one.
func (a *App) StopTask(ctx context.Context, taskRef string) (StoppedTask, error) {
	var out StoppedTask
	if a.Runtime == nil || a.Runtime.Exec == nil {
		return out, errNoRuntime
	}
	var t store.Task
	var closed []string
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		if t, err = tx.TaskByRef(taskRef); err != nil {
			return err
		}
		subs, err := tx.Subs(t.ID)
		if err != nil {
			return err
		}
		extra, err := tx.TaskWorktrees(t.ID)
		if err != nil {
			return err
		}
		for _, s := range subs {
			if s.Status != model.SubActive && len(trees(s, extra[s.ID])) > 0 {
				closed = append(closed, s.Suffix)
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	// The session lives in its own workspace without a worktree, so close the whole workspace.
	if term := a.sessionTab(ctx, t); term != "" {
		if err := a.Runtime.Exec.CloseSpace(ctx, term); err != nil {
			return out, i18n.Errorf("tab %s: %w", term, err)
		}
		out.Tabs++
	}
	if t.SessionTerminal != "" {
		if err := a.store.Write(ctx, func(tx *store.Tx) error { return tx.SetTaskSession(t.ID, "", "") }); err != nil {
			return out, err
		}
	}
	for _, suffix := range closed {
		res, err := a.StopAgents(ctx, t.Key(), suffix)
		var ue *UsageError
		if errors.As(err, &ue) {
			out.Kept = append(out.Kept, suffix+": "+ue.Error())
			continue
		}
		if err != nil {
			return out, i18n.Errorf("subtask %s: %w", suffix, err)
		}
		out.Tabs += res.Tabs
		out.Worktrees = append(out.Worktrees, res.Worktrees...)
	}
	return out, nil
}
