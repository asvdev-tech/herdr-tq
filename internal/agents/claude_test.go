package agents

import (
	"strings"
	"testing"
)

func TestClaudeArgs(t *testing.T) {
	cases := []struct{ in, want []string }{
		{[]string{"corp", "ai", "claude", "--no-proxy"}, []string{"corp", "ai", "claude", "--no-proxy", "--", "--remote-control", "X"}},
		{[]string{"corp", "ai", "claude", "--", "--model", "opus"}, []string{"corp", "ai", "claude", "--", "--model", "opus", "--remote-control", "X"}},
		{[]string{"claude"}, []string{"claude", "--remote-control", "X"}},
	}
	for _, c := range cases {
		if got := ClaudeArgs(c.in, "--remote-control", "X"); strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%v → %v, expected %v", c.in, got, c.want)
		}
	}
}
