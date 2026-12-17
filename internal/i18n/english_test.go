package i18n

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// Files that may hold Cyrillic: translation catalogs and Russian search words for Russian-speaking users.
var cyrillicAllowed = []string{
	"internal/i18n/",
	"herdr-app/tq-board/main.js",  // RU catalog of the board
	"herdr-app/tq-board/mod.json", // palette search words
	"skills/tq/SKILL.md",          // Russian trigger phrases in the description
}

// tq is written in English; other languages live only in catalogs, so a forgotten untranslated string fails here.
func TestEnglishOnly(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		for _, a := range cyrillicAllowed {
			if strings.HasPrefix(filepath.ToSlash(rel), a) {
				return nil
			}
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(b, 0) >= 0 {
			return nil // binary: images
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.ContainsFunc(line, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) {
				t.Errorf("%s:%d: Cyrillic outside a catalog", rel, i+1)
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
