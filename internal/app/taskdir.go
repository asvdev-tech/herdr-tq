package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// taskDir is the task folder <tasks_dir>/<key>, created on first use. A name taken by another folder gets
// -2, -3…; the path is stored in the task, so later runs reuse it.
func (a *App) taskDir(ctx context.Context, taskID int64) (string, error) {
	var dir string
	err := a.store.Write(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByID(taskID)
		if err != nil {
			return err
		}
		if dir = t.Dir; dir != "" {
			return os.MkdirAll(dir, 0o755)
		}
		root := config.Expand(a.cfg.TasksDir)
		if err := os.MkdirAll(root, 0o755); err != nil {
			return err
		}
		for i := 1; ; i++ {
			dir = filepath.Join(root, t.Key())
			if i > 1 {
				dir += fmt.Sprintf("-%d", i)
			}
			err := os.Mkdir(dir, 0o755)
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := tx.SetTaskDir(t.ID, dir); err != nil {
				return err
			}
			return tx.AddEvent(t.ID, nil, a.Actor, "task.dir_created", payload(map[string]any{"dir": dir}))
		}
	})
	return dir, err
}

func (a *App) TaskDir(ctx context.Context, taskRef string) (string, error) {
	var id int64
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		t, err := tx.TaskByRef(taskRef)
		id = t.ID
		return err
	}); err != nil {
		return "", err
	}
	return a.taskDir(ctx, id)
}

// RemovedDir is what tq dir rm did.
type RemovedDir struct {
	Task string `json:"task"`
	Dir  string `json:"dir,omitempty"`
}

// RemoveTaskDir removes the task folder; a non-empty one only with a reason, as it may hold needed artifacts.
func (a *App) RemoveTaskDir(ctx context.Context, taskRef, reason string) (RemovedDir, error) {
	var t store.Task
	if err := a.store.Read(ctx, func(tx *store.Tx) error {
		var err error
		t, err = tx.TaskByRef(taskRef)
		return err
	}); err != nil {
		return RemovedDir{}, err
	}
	out := RemovedDir{Task: t.Key(), Dir: t.Dir}
	if t.Dir == "" {
		return out, nil
	}
	root := config.Expand(a.cfg.TasksDir)
	if rel, err := filepath.Rel(root, t.Dir); err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return out, usage("folder %s is not inside tasks_dir (%s) — remove it yourself", t.Dir, root)
	}
	if a.Runtime != nil && a.Runtime.Exec != nil && a.sessionTab(ctx, t) != "" {
		return out, usage("a task session is working in the folder — close it first: tq stop %s", t.Key())
	}
	entries, err := os.ReadDir(t.Dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return out, err
	}
	if len(entries) > 0 && strings.TrimSpace(reason) == "" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return out, &model.NeedsReasonError{Violations: []model.Violation{{
			Code: "dir_not_empty", Message: i18n.T("in folder %s: %s", t.Dir, strings.Join(names, ", ")), Items: names,
		}}}
	}
	if err := os.RemoveAll(t.Dir); err != nil {
		return out, err
	}
	return out, a.store.Write(ctx, func(tx *store.Tx) error {
		if err := tx.SetTaskDir(t.ID, ""); err != nil {
			return err
		}
		return tx.AddEvent(t.ID, nil, a.Actor, "task.dir_removed", payload(map[string]any{"dir": t.Dir, "files": len(entries), "reason": reason}))
	})
}
