package herdrapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Herdr loads main.js as an ES module, so a syntax error means the board won't open. node --check
// catches it only for a .mjs file and silently passes a .js one.
func TestModSyntax(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node: cannot check the mod syntax")
	}
	src, err := Mod.ReadFile("tq-board/main.js")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "main.mjs")
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "--check", path).CombinedOutput(); err != nil {
		t.Fatalf("main.js does not parse:\n%s", out)
	}
}
