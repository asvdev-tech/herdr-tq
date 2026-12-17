package agents

import (
	"os"
	"testing"
)

// Tests must not see the developer's global git config: commit signing, hooks, url.insteadOf.
func TestMain(m *testing.M) {
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}
