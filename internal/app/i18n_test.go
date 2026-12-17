package app

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

func TestAgentTextFollowsLanguage(t *testing.T) {
	i18n.SetLanguage("ru")
	t.Cleanup(func() { i18n.SetLanguage("en") })
	ru := i18n.Keys("ru")["Automated review finished with comments: %s. Sort them out with the skill %s: what to fix, what not and why — and ask me here before fixing."]
	if got, want := reviewText("tq-pr", []string{"x"}), fmt.Sprintf(ru, "x", "tq-pr"); ru == "" || got != want {
		t.Fatalf("Russian agent message: %q, want %q", got, want)
	}
}

// usage and docEdit.changed translate their format, which the i18n package test does not see.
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
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				if fn.Name != "usage" {
					return true
				}
			case *ast.SelectorExpr:
				if fn.Sel.Name != "changed" {
					return true
				}
			default:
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
