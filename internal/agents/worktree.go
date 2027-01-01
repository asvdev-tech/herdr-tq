package agents

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/xexec"
)

// Worktree prepares <dir>/<repo>/<branch> from a fresh default branch. An existing one is left as is:
// the agent may have left work there.
func Worktree(ctx context.Context, repo, dir, branch string) (string, error) {
	repo = strings.TrimRight(repo, "/")
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		return "", i18n.Errorf("%s is not a git repository", repo)
	}
	path := filepath.Join(dir, filepath.Base(repo), strings.ReplaceAll(branch, "/", "-"))
	if _, err := os.Stat(path); err == nil {
		// The path uses the dir name, so two repositories with the same name collide.
		common, err := xexec.Git(ctx, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err == nil && !samePath(common, filepath.Join(repo, ".git")) {
			return "", i18n.Errorf("%s is taken by a worktree of another repository: %s", path, filepath.Dir(common))
		}
		return path, nil
	}
	base, err := xexec.Git(ctx, repo, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		base = "origin/master"
	}
	if _, err := xexec.Git(ctx, repo, "fetch", "--quiet", "origin", strings.TrimPrefix(base, "origin/")); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	args := []string{"worktree", "add", "--quiet", path}
	if _, err := xexec.Git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		args = append(args, branch)
	} else if _, err := xexec.Git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
		args = append(args, "-b", branch, "origin/"+branch)
	} else {
		args = append(args, "-b", branch, base)
	}
	if _, err := xexec.Git(ctx, repo, args...); err != nil {
		return "", err
	}
	return path, nil
}

// Unsaved lists uncommitted files and commits on no remote branch; empty — the worktree can go safely.
func Unsaved(ctx context.Context, path string) (string, error) {
	var left []string
	status, err := xexec.Git(ctx, path, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if status != "" {
		left = append(left, i18n.T("uncommitted files: %d", len(strings.Split(status, "\n"))))
	}
	commits, err := xexec.Git(ctx, path, "log", "--oneline", "HEAD", "--not", "--remotes")
	if err != nil {
		return "", err
	}
	if commits != "" {
		left = append(left, i18n.T("unpushed commits: %d", len(strings.Split(commits, "\n"))))
	}
	return strings.Join(left, ", "), nil
}

// RemoveWorktree keeps the branch, so the worktree can be recreated from it. A folder deleted by hand
// only leaves git's record, which prune drops; a missing clone has nothing to drop.
func RemoveWorktree(ctx context.Context, repo, path string) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		xexec.Git(ctx, repo, "worktree", "prune")
		return nil
	}
	_, err := xexec.Git(ctx, repo, "worktree", "remove", path)
	return err
}

func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// Pushed checks that sha (empty — a clean HEAD) of worktree path reached origin's default branch;
// an error means it did not.
func Pushed(ctx context.Context, path, sha string) (repo, commit, branch string, err error) {
	if sha == "" {
		if status, err := xexec.Git(ctx, path, "status", "--porcelain", "--untracked-files=no"); err != nil || status != "" {
			return "", "", "", cmpErr(err, i18n.Errorf("%s has uncommitted changes — commit and push", path))
		}
		sha = "HEAD"
	}
	if repo, err = xexec.Git(ctx, path, "remote", "get-url", "origin"); err != nil {
		return "", "", "", err
	}
	base, err := xexec.Git(ctx, path, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		base = "origin/master"
	}
	branch = strings.TrimPrefix(base, "origin/")
	if _, err := xexec.Git(ctx, path, "fetch", "--quiet", "origin", branch); err != nil {
		return "", "", "", err
	}
	if commit, err = xexec.Git(ctx, path, "rev-parse", "--verify", sha+"^{commit}"); err != nil {
		return "", "", "", i18n.Errorf("commit %s is not in %s", sha, path)
	}
	if _, err := xexec.Git(ctx, path, "merge-base", "--is-ancestor", commit, "FETCH_HEAD"); err != nil {
		return "", "", "", i18n.Errorf("commit %s from %s is not in origin/%s — push it: git push origin %s:%s", commit[:9], path, branch, sha, branch)
	}
	return repo, commit, branch, nil
}

func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

// Git — git operations on the subtask's clone and worktrees; the app depends on this, not on the git binary.
type Git interface {
	Worktree(ctx context.Context, repo, dir, branch string) (string, error)
	Unsaved(ctx context.Context, path string) (string, error)
	RemoveWorktree(ctx context.Context, repo, path string) error
	Pushed(ctx context.Context, path, sha string) (repo, commit, branch string, err error)
}

// GitCLI is Git through the git binary.
type GitCLI struct{}

func (GitCLI) Worktree(ctx context.Context, repo, dir, branch string) (string, error) {
	return Worktree(ctx, repo, dir, branch)
}
func (GitCLI) Unsaved(ctx context.Context, path string) (string, error) { return Unsaved(ctx, path) }
func (GitCLI) RemoveWorktree(ctx context.Context, repo, path string) error {
	return RemoveWorktree(ctx, repo, path)
}
func (GitCLI) Pushed(ctx context.Context, path, sha string) (string, string, string, error) {
	return Pushed(ctx, path, sha)
}
