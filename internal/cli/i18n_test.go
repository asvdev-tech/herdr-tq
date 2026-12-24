package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// usageErr translates its format inside, so the i18n package test does not see these literals.
func TestUsageFormatsTranslated(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	ru := i18n.Keys("ru")
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if fn, ok := call.Fun.(*ast.Ident); !ok || fn.Name != "usageErr" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Errorf("%s: format is not a literal", fset.Position(call.Pos()))
				return true
			}
			s, _ := strconv.Unquote(lit.Value)
			if _, ok := ru[s]; !ok {
				t.Errorf("%s: no Russian translation: %q", fset.Position(lit.Pos()), s)
			}
			return true
		})
	}
}

// Arguments and flag placeholders that read the same in every language need no catalog entry.
var plain = map[string]bool{"<KEY>...": true, "[start|stop|status]": true,
	"R": true, "P": true, "N": true, "KEY": true, "PATH": true, "URL": true, "SHA": true, "F|-": true, "30": true, "YYYY-MM-DD|Nd": true}

func TestHelpTableTranslated(t *testing.T) {
	ru := i18n.Keys("ru")
	for _, c := range commands {
		texts := append([]string{c.group, c.args, c.help}, c.more...)
		for _, f := range c.flags {
			if _, placeholder, ok := strings.Cut(f, " "); ok && !plain[placeholder] {
				texts = append(texts, f)
			}
		}
		for _, s := range texts {
			if _, ok := ru[s]; s != "" && !plain[s] && !ok {
				t.Errorf("tq %s: no Russian translation: %q", c.name, s)
			}
		}
	}
}

func TestRussianOutput(t *testing.T) {
	dir := setup(t)
	t.Cleanup(func() { i18n.SetLanguage("en") })
	path := filepath.Join(dir, "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte("language = \"ru\"\n"), raw...), 0o644); err != nil {
		t.Fatal(err)
	}
	ru := i18n.Keys("ru")
	if out := mustRun(t, "list"); !strings.Contains(out, ru["no tasks: tq new <title> or tq import KEY"]) {
		t.Fatalf("list is not in Russian:\n%s", out)
	}
	want := strings.Replace(ru["usage: %s"], "%s", "tq show "+ru["<task>"], 1)
	if out, code := run(t, "show"); code != 2 || !strings.Contains(out, want) {
		t.Fatalf("usage error is not in Russian, want %q:\n%s", want, out)
	}
}
