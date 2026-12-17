package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileIn(t *testing.T) {
	t.Parallel()
	dir, other := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(dir, "pkg"), 0o755)
	os.WriteFile(filepath.Join(dir, "pkg", "a.go"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "README.md"), nil, 0o644)
	os.WriteFile(filepath.Join(other, "values.yaml"), nil, 0o644)
	dirs := []string{dir, other}
	sub := filepath.Join(dir, "pkg")
	cases := []struct{ cwd, file, want string }{
		{sub, "a.go", filepath.Join(sub, "a.go")},                     // from the current directory
		{sub, "README.md", filepath.Join(dir, "README.md")},           // not in cwd, so from the worktree root
		{"/elsewhere", "pkg/a.go", filepath.Join(dir, "pkg", "a.go")}, // cwd outside worktrees
		{sub, "values.yaml", filepath.Join(other, "values.yaml")},     // in the second repository
	}
	for _, c := range cases {
		if got, err := fileIn(dirs, c.cwd, c.file); err != nil || got != c.want {
			t.Errorf("%s from %s: %q, %v", c.file, c.cwd, got, err)
		}
	}
	for _, bad := range []string{"nope.go", "/etc/hosts"} {
		if _, err := fileIn(dirs, dir, bad); err == nil {
			t.Errorf("%s: expected an error", bad)
		}
	}
	if treeOf(dirs, filepath.Join(other, "values.yaml")) != other || treeOf(dirs, dir+"x") != "" {
		t.Error("treeOf: the file's worktree")
	}
}
