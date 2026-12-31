package agents

import "testing"

func TestParseState(t *testing.T) {
	cases := map[string]bool{
		`{"state":"live","turn":4,"foreground":{"name":"zsh"},"status":null}`:                    false,
		`{"state":"live","turn":0,"foreground":{"name":"zsh"},"status":null}`:                    true,
		`{"state":"live","turn":4,"foreground":{"name":"claude"},"status":{"state":"idle"}}`:     true,
		`{"state":"finished","turn":4,"foreground":{"name":"claude"},"status":{"state":"done"}}`: false,
	}
	for raw, live := range cases {
		st, err := parseState([]byte(raw))
		if err != nil || st.Live != live {
			t.Errorf("%s: live=%v, expected %v (%v)", raw, st.Live, live, err)
		}
	}
}

func TestRunsSession(t *testing.T) {
	get := func(argv string) []byte {
		return []byte(`{"argv":["zsh","-lic","claude","--session-id","abc"],"foreground":{"argv":` + argv + `},"labels":{"herdr.space":"sp1"}}`)
	}
	cases := []struct {
		argv string
		ok   bool
	}{
		{`["claude","--session-id","abc","brief"]`, true},
		{`["wrapper","claude","--","--resume","abc"]`, true},
		{`["claude","--session-id","other"]`, false},
		{`["claude","--session-id","other","abc"]`, false}, // the id in the brief text is not the session
		{`["zsh"]`, false}, // the agent exited: only the wrapping shell has the id
	}
	for _, c := range cases {
		space, ok := runsSession(get(c.argv), "abc")
		if ok != c.ok || ok && space != "sp1" {
			t.Errorf("%s: %q %v", c.argv, space, ok)
		}
	}
}
