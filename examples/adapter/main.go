// A sample external tq adapter (skills/tq/references/adapters.md): copy it and replace the stubs with calls to your system.
//
//	[adapters]
//	releases = ["/path/to/adapter", "releases"]
//
// Check it with: tq adapter check releases.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// The task from tq: only the fields this adapter needs.
type target struct {
	Key  string `json:"key"`
	Subs []struct {
		Suffix string `json:"suffix"`
		PRs    []struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
			URL    string `json:"url"`
			State  string `json:"state"`
			Head   string `json:"head"`
		} `json:"prs"`
	} `json:"subs"`
}

type release struct {
	Sub        string    `json:"sub"`
	Started    bool      `json:"started"`
	Deployed   bool      `json:"deployed"`
	Version    string    `json:"version,omitempty"`
	DeployedAt time.Time `json:"deployed_at,omitzero"`
}

func main() {
	if len(os.Args) < 2 {
		fail("fact kind: releases")
	}
	var t target
	if err := json.NewDecoder(os.Stdin).Decode(&t); err != nil {
		fail("task on stdin: " + err.Error())
	}
	switch os.Args[1] {
	case "releases":
		out := []release{}
		for _, s := range t.Subs {
			for _, p := range s.PRs {
				if p.State != "merged" {
					continue
				}
				// Stub: ask your system which release has the PR commit and whether it is deployed.
				out = append(out, release{Sub: s.Suffix, Started: true, Deployed: true, Version: "v1", DeployedAt: time.Now().UTC()})
				break
			}
		}
		json.NewEncoder(os.Stdout).Encode(out)
	default:
		fail("the sample only does releases; prs, images and notices follow the same pattern")
	}
}

// fail: stderr goes to the watcher log, the exit code is non-zero.
func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
