package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/model"
)

func TestTaskDir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-7", ""))(t)
	root := a.cfg.TasksDir
	if err := os.MkdirAll(filepath.Join(root, "PROJ-7"), 0o755); err != nil { // someone else's folder with the same name
		t.Fatal(err)
	}
	dir := must(a.TaskDir(ctx, "PROJ-7"))(t)
	if dir != filepath.Join(root, "PROJ-7-2") {
		t.Fatalf("a taken name gets a suffix: %s", dir)
	}
	if again := must(a.TaskDir(ctx, "PROJ-7"))(t); again != dir {
		t.Fatalf("again, the same folder: %s", again)
	}
	if v := must(a.Show(ctx, "PROJ-7"))(t); v.Dir != dir {
		t.Fatalf("the board sees the folder: %q", v.Dir)
	}

	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := a.RemoveTaskDir(ctx, "PROJ-7", "")
	var nr *model.NeedsReasonError
	if !errors.As(err, &nr) || nr.Violations[0].Items[0] != "notes.md" {
		t.Fatalf("non-empty without a reason lists the files: %v", err)
	}
	must(a.RemoveTaskDir(ctx, "PROJ-7", "not needed"))(t)
	if dirExists(dir) {
		t.Fatal("folder not removed")
	}
	if v := must(a.Show(ctx, "PROJ-7"))(t); v.Dir != "" {
		t.Fatalf("no folder after removal: %q", v.Dir)
	}
}

func TestTaskDirOutsideRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t)
	must(a.NewTask(ctx, "X", "PROJ-8", ""))(t)
	must(a.TaskDir(ctx, "PROJ-8"))(t)
	a.cfg.TasksDir = t.TempDir() // tasks_dir changed: tq does not delete the old folder
	if _, err := a.RemoveTaskDir(ctx, "PROJ-8", "x"); err == nil {
		t.Fatal("a folder outside tasks_dir is an error, not a removal")
	}
}
