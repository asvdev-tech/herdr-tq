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
