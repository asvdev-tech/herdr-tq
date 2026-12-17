package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Tests must not see the developer's environment: global git config (commit signing, hooks), the tq registry,
// the time zone (briefs print local time).
func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Unsetenv("TQ_HOME")
	os.Unsetenv("TQ_CONFIG")
	code := m.Run()
	if dir, err := repoTemplate(); err == nil {
		os.RemoveAll(filepath.Dir(dir))
	}
	os.Exit(code)
}
