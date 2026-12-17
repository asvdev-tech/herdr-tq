package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/app"
	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// edit is tq edit; --export puts the file into the task folder, opens it in the IDE and prints the path —
// that is how the board edits.
func (r *runner) edit(ctx context.Context, ref, file string, print, export bool) error {
	switch {
	case print:
		doc, err := r.app.ExportTask(ctx, ref)
		if err != nil {
			return err
		}
		if r.json {
			r.print(map[string]string{"doc": doc})
		} else {
			fmt.Fprint(r.out, doc)
		}
		return nil
	case export:
		path, err := r.exportDoc(ctx, ref)
		if err != nil {
			return err
		}
		opened, err := r.app.OpenFile(filepath.Dir(path), path)
		if err != nil {
			opened.Editor = "" // without an IDE the board opens the file itself
		}
		if r.json {
			r.print(map[string]string{"path": path, "editor": opened.Editor})
		} else {
			fmt.Fprintln(r.out, path)
		}
		return nil
	case file != "":
		var b []byte
		var err error
		if file == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(file)
		}
		if err != nil {
			return err
		}
		return r.applyDoc(ctx, ref, string(b))
	}
	return r.editInteractive(ctx, ref)
}

func (r *runner) exportDoc(ctx context.Context, ref string) (string, error) {
	doc, err := r.app.ExportTask(ctx, ref)
	if err != nil {
		return "", err
	}
	dir, err := r.app.TaskDir(ctx, ref)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "edit.toml")
	return path, os.WriteFile(path, []byte(doc), 0o644)
}

func (r *runner) applyDoc(ctx context.Context, ref, text string) error {
	doc, err := app.ParseTaskDoc(text)
	if err != nil {
		return err
	}
	res, err := r.app.EditTask(ctx, ref, doc)
	if err != nil {
		return err
	}
	if r.json {
		r.print(res)
		return nil
	}
	if len(res.Changes) == 0 {
		fmt.Fprintln(r.out, i18n.T("no changes"))
		return nil
	}
	for _, c := range res.Changes {
		fmt.Fprintln(r.out, "·", c)
	}
	return nil
}

// editInteractive keeps the file on error so the edits survive: fix it and apply with --file.
func (r *runner) editInteractive(ctx context.Context, ref string) error {
	doc, err := r.app.ExportTask(ctx, ref)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "tq-edit-*.toml")
	if err != nil {
		return err
	}
	path := f.Name()
	if _, err := f.WriteString(doc); err != nil {
		f.Close()
		return err
	}
	f.Close()
	argv := strings.Fields(cmpOr(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi"))
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:], path)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return i18n.Errorf("editor %s: %w", argv[0], err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(b) == doc {
		os.Remove(path)
		fmt.Fprintln(r.out, i18n.T("no changes"))
		return nil
	}
	if err := r.applyDoc(ctx, ref, string(b)); err != nil {
		return i18n.Errorf("%w\nedits saved in %s — fix them and run tq edit %s --file %s", err, path, ref, path)
	}
	os.Remove(path)
	return nil
}

func cmpOr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
