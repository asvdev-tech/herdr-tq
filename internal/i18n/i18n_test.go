package i18n

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestTranslate(t *testing.T) {
	register("ru", map[string]string{"test: %d tasks": "тест: задач %d"})
	defer SetLanguage("en")
	if got := T("test: %d tasks", 3); got != "test: 3 tasks" {
		t.Fatalf("en: %q", got)
	}
	SetLanguage("ru")
	if got := T("test: %d tasks", 3); got != "тест: задач 3" {
		t.Fatalf("ru: %q", got)
	}
	base := errors.New("x")
	if err := Errorf("test: %d tasks: %w", 1, base); !errors.Is(err, base) {
		t.Fatalf("%%w lost: %v", err)
	}
	SetLanguage("xx")
	if Language() != "en" {
		t.Fatal("unknown language falls back to English")
	}
}

// Every literal passed to T or Errorf has a Russian translation: a forgotten one would show English in
// the middle of a Russian interface.
func TestRussianCatalogComplete(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	var missing []string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "T" && sel.Sel.Name != "Errorf") {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "i18n" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, _ := strconv.Unquote(lit.Value)
			if _, ok := catalogs["ru"][s]; !ok {
				missing = append(missing, fset.Position(lit.Pos()).String()+": "+s)
			}
			return true
		})
		return nil
	})
	if len(missing) > 0 {
		t.Errorf("no Russian translation:\n%s", strings.Join(missing, "\n"))
	}
}
