package app

import (
	"context"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// branchName is the subtask branch, the same in all its repositories: the board finds PRs by it.
func branchName(t store.Task, s store.Subtask) string {
	if s.Branch != "" {
		return s.Branch
	}
	if t.Ticket != "" {
		// #17 and repo#17 are not valid in git refs and shells: they become 17 and repo-17.
		return strings.Trim(strings.ReplaceAll(t.Ticket, "#", "-"), "-") + "-" + s.Suffix
	}
	return strings.ToLower(t.Key()) + "-" + s.Suffix
}

// trees lists all subtask worktrees: the main one first, then other repositories.
func trees(s store.Subtask, extra []store.Worktree) []store.Worktree {
	var out []store.Worktree
	if s.Worktree != "" {
		out = append(out, store.Worktree{SubID: s.ID, Repo: config.Expand(s.Repo), Path: s.Worktree})
	}
	return append(out, extra...)
}

func treePaths(ws []store.Worktree) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Path)
	}
	return out
}

func (a *App) subTrees(ctx context.Context, taskRef, suffix, cwd string) (store.Subtask, []store.Worktree, error) {
	var s store.Subtask
	var ws []store.Worktree
	err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		if taskRef != "" {
			_, s, err = a.taskSub(tx, taskRef, suffix)
		} else if s, err = tx.SubByWorktree(cwd); err != nil {
			return usage("directory %s is not a subtask worktree — name the subtask: <task>/<suffix>", cwd)
		}
		if err != nil {
			return err
		}
		extra, err := tx.TaskWorktrees(s.TaskID)
		ws = trees(s, extra[s.ID])
		return err
	})
	return s, ws, err
}

// AddWorktree adds another repository to the subtask: a worktree on its branch next to the others, so tq
// shows it on the card, finds the subtask by it and removes it together with the subtask.
func (a *App) AddWorktree(ctx context.Context, taskRef, suffix, cwd, clone string) (string, error) {
	repo, err := gitRepoPath(clone)
	if err != nil {
		return "", err
	}
	s, ws, err := a.subTrees(ctx, taskRef, suffix, cwd)
	if err != nil {
		return "", err
	}
	for _, w := range ws {
		if w.Repo == repo && dirExists(w.Path) {
			return w.Path, nil
		}
	}
	var t store.Task
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		t, err = tx.TaskByID(s.TaskID)
		return err
	}); err != nil {
		return "", err
	}
	if s.Worktree == "" {
		return "", usage("subtask %s has no main worktree yet: start its agent first", s.Suffix)
	}
	path, err := a.git().Worktree(ctx, repo, config.Expand(a.cfg.WorktreesDir), branchName(t, s))
	if err != nil {
		return "", err
	}
	return path, a.store.Write(ctx, func(tx *store.Tx) error {
		if err := tx.AddSubWorktree(store.Worktree{SubID: s.ID, Repo: repo, Path: path}); err != nil {
			return err
		}
		return tx.AddEvent(t.ID, &s.ID, a.Actor, "worktree.added", payload(map[string]any{"repo": repo, "path": path}))
	})
}
