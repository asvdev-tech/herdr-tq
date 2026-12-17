package app

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/editor"
)

// Opened is what tq open passed to the IDE.
type Opened struct {
	Editor string `json:"editor"`
	Dir    string `json:"dir"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
}

// OpenInEditor opens the subtask worktree or a file in the IDE, with the file's worktree as the project.
// Without a reference the subtask comes from cwd; a relative path is tried from cwd, then each worktree root.
func (a *App) OpenInEditor(ctx context.Context, taskRef, suffix, cwd, file string, line int) (Opened, error) {
	out := Opened{Editor: a.cfg.Editor, Line: line}
	e, ok := a.cfg.Editors[a.cfg.Editor]
	if !ok {
		return out, usage("no IDE chosen: set editor in the tq config — openidea, idea, goland, zed, code or your own from [editors]")
	}
	if a.Runtime == nil || a.Runtime.StartEditor == nil {
		return out, errNoRuntime
	}
	s, ws, err := a.subTrees(ctx, taskRef, suffix, cwd)
	if err != nil {
		return out, err
	}
	var dirs []string
	for _, w := range ws {
		if dirExists(w.Path) {
			dirs = append(dirs, w.Path)
		}
	}
	if len(dirs) == 0 {
		return out, usage("subtask %s has no worktree: starting its agent creates one", s.Suffix)
	}
	out.Dir = cmp.Or(treeOf(dirs, cwd), dirs[0])
	if file != "" {
		p, err := fileIn(dirs, cwd, file)
		if err != nil {
			return out, err
		}
		if out.Dir = treeOf(dirs, p); p != out.Dir {
			out.File = p
		}
	}
	argv, err := editor.Command(e, out.Dir, out.File, line, a.Runtime.FindApp)
	if err != nil {
		return out, err
	}
	return out, a.Runtime.StartEditor(argv)
}

// OpenFile opens a file outside worktrees (e.g. a tq edit export) in the configured IDE; dir is the IDE project.
func (a *App) OpenFile(dir, file string) (Opened, error) {
	out := Opened{Editor: a.cfg.Editor, Dir: dir, File: file}
	e, ok := a.cfg.Editors[a.cfg.Editor]
	if !ok {
		return out, usage("no IDE chosen: set editor in the tq config — openidea, idea, goland, zed, code or your own from [editors]")
	}
	if a.Runtime == nil || a.Runtime.StartEditor == nil {
		return out, errNoRuntime
	}
	argv, err := editor.Command(e, dir, file, 0, a.Runtime.FindApp)
	if err != nil {
		return out, err
	}
	return out, a.Runtime.StartEditor(argv)
}

func fileIn(dirs []string, cwd, file string) (string, error) {
	var tries []string
	if filepath.IsAbs(file) {
		tries = []string{file}
	} else {
		if treeOf(dirs, cwd) != "" {
			tries = append(tries, filepath.Join(cwd, file))
		}
		for _, d := range dirs {
			tries = append(tries, filepath.Join(d, file))
		}
	}
	for _, p := range tries {
		if _, err := os.Stat(p); err == nil {
			if treeOf(dirs, p) == "" {
				return "", usage("%s is not in a subtask worktree", file)
			}
			return p, nil
		}
	}
	return "", usage("no file %s in the subtask worktrees: %s", file, strings.Join(dirs, ", "))
}

// treeOf is the worktree containing p; empty if none.
func treeOf(dirs []string, p string) string {
	best := ""
	for _, d := range dirs {
		if (p == d || strings.HasPrefix(p, d+string(filepath.Separator))) && len(d) > len(best) {
			best = d
		}
	}
	return best
}
