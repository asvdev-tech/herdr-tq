package app

import (
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/store"
	"os"
	"path/filepath"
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

func (a *App) setRepo(tx *store.Tx, s store.Subtask, abs string, trust bool) error {
	if err := tx.SetSubRepo(s.ID, abs); err != nil {
		return err
	}
	if trust {
		return tx.TrustRepo(abs)
	}
	return nil
}
