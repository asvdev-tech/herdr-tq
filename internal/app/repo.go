package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/store"
)

// gitRepoPath is the absolute path of a local clone; anything else is an error.
func gitRepoPath(path string) (string, error) {
	abs, err := filepath.Abs(config.Expand(path))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(abs, ".git")); err != nil {
		return "", usage("%s is not a git repository", abs)
	}
	return abs, nil
}

// optRepoPath: an empty path stays empty (a route without code); anything else must be a local clone.
func optRepoPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	return gitRepoPath(path)
}

func (a *App) setRepo(tx *store.Tx, s store.Subtask, abs string, trust bool) error {
	if err := tx.SetSubRepo(s.ID, abs); err != nil {
		return err
	}
	if abs != "" {
		if _, err := tx.CloseRequests(s.TaskID, &s.ID, model.ReqNoRepo); err != nil {
			return err
		}
	}
	if trust {
		return tx.TrustRepo(abs)
	}
	return nil
}

// RemindRepo calls me about subtasks on a code route that were created without a repository before tq
// required one: their agent would fail only at launch.
func (a *App) RemindRepo(ctx context.Context) error {
	return a.store.Write(ctx, func(tx *store.Tx) error {
		tasks, err := tx.Tasks(false)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			subs, err := tx.Subs(t.ID)
			if err != nil {
				return err
			}
			for _, s := range subs {
				if s.Status != model.SubActive || s.Repo != "" || !a.cfg.Routes[s.Route].NeedsRepo() {
					continue
				}
				text := i18n.T("Subtask %s has no repository, and route %s works with code: tq sub update %s/%s --repo <path to clone>", s.Suffix, s.Route, t.Key(), s.Suffix)
				if _, err := tx.OpenRequestOnce(t.ID, &s.ID, model.ReqNoRepo, text, "no_repo"); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
