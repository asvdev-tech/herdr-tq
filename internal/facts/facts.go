// Package facts: what the watcher learns from external systems (PRs, releases, images) and for which targets.
package facts

import (
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
)

// ErrAuth: the adapter needs a login (exit code 4); it is not called again this pass, other tasks would fail too.
var ErrAuth error = authErr{}

type authErr struct{}

func (authErr) Error() string { return i18n.T("the adapter needs a login") }

// PRFact: Sub is the subtask suffix if the PR could be linked to one.
// JSON field names are the external adapter contract (skills/tq/references/adapters.md).
type PRFact struct {
	Sub         string `json:"sub"`
	Repo        string `json:"repo"`
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"` // open | merged | declined
	Head        string `json:"head"`
	CI          string `json:"ci"` // ok | failed | running | none
	OpenThreads int    `json:"open_threads"`
	Source      string `json:"source,omitempty"` // tracker | branch | manual | agent | adapter

	AutoReviewDone     bool    `json:"auto_review_done,omitempty"`
	AutoReviewCommit   string  `json:"auto_review_commit,omitempty"` // short SHA the automated review looked at
	AutoReviewFindings int     `json:"auto_review_findings,omitempty"`
	FailedBuilds       []Build `json:"failed_builds,omitempty"` // failed CI builds for head
	Conflict           bool    `json:"conflict,omitempty"`      // conflicts with the target branch
	Review             string  `json:"review,omitempty"`        // people's verdict on head: approved | changes | ""
	// CanMerge: the hosting would merge the PR now (approvals, checks, conflicts by its own rules); nil — unknown.
	CanMerge *bool `json:"can_merge,omitempty"`
	// MergeCommit is how the PR landed in the default branch (merge or squash); empty — the source does not know.
	MergeCommit string `json:"merge_commit,omitempty"`
}

// Build is a CI build for a PR commit.
type Build struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// WatchSub is what the watcher needs about a subtask to find release facts.
type WatchSub struct {
	Suffix     string      `json:"suffix"`
	Until      string      `json:"until,omitempty"`
	Release    string      `json:"release,omitempty"` // how the route learns of a rollout: until of its release-wait stage (model.Waits[].Release)
	StartAfter string      `json:"start_after,omitempty"`
	Phase      model.Phase `json:"phase"`
	PRs        []PR        `json:"prs"`
	// Commits pushed to the default branch without a PR by a push-stage agent; releases are found by them too.
	Commits []Commit `json:"commits,omitempty"`
	// Signal is the event the subtask's watcher stage waits for (until = "signal").
	Signal string `json:"signal,omitempty"`
	// Branch and Clone let the adapter find a PR without a link.
	Branch string `json:"branch,omitempty"`
	Clone  string `json:"clone,omitempty"`
}

// WatchTarget is a task the watcher gathers facts for.
type WatchTarget struct {
	TaskID  int64             `json:"-"`
	Key     string            `json:"key"`
	Tickets []string          `json:"tickets"` // ticket keys of the task: adapters find PRs by them
	Subs    []WatchSub        `json:"subs"`
	Known   map[string]string `json:"known"` // "project/repo#number" → last known PR state
}

// ReleaseFact is about the release containing the subtask commit.
type ReleaseFact struct {
	Sub        string    `json:"sub"`
	Started    bool      `json:"started"`
	Deployed   bool      `json:"deployed"`
	Version    string    `json:"version,omitempty"`
	DeployedAt time.Time `json:"deployed_at,omitzero"`
	Failed     bool      `json:"failed,omitempty"` // the rollout failed or was rolled back
	Failure    string    `json:"failure,omitempty"`
	URL        string    `json:"url,omitempty"` // the failed build or rollout: tq asks ci_log for its digest
}

// NoticeFact is what the adapter wants me to see that tq does not model itself. The adapter reports all
// current notices each pass: one it stops reporting is closed.
type NoticeFact struct {
	Sub  string     `json:"sub,omitempty"`
	Key  string     `json:"key"` // a key once shown never opens a request again
	Tone model.Tone `json:"tone"`
	Text string     `json:"text"`
}

// SignalFact: the event Name happened for subtask Sub (done), or went wrong (failed, with what in Text).
type SignalFact struct {
	Sub    string `json:"sub"`
	Name   string `json:"name"`
	Done   bool   `json:"done,omitempty"`
	Failed bool   `json:"failed,omitempty"`
	Text   string `json:"text,omitempty"`
	URL    string `json:"url,omitempty"`
}

// ImageFact: images from the subtask's merged PRs and which are not in the registry yet.
type ImageFact struct {
	Sub     string   `json:"sub"`
	Images  []string `json:"images"`
	Missing []string `json:"missing"`
}

// PR — a known PR of a subtask as adapters see it; decoupled from the store schema on purpose.
type PR struct {
	Repo        string `json:"repo"`
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"`
	Head        string `json:"head"`
	CI          string `json:"ci"`
	OpenThreads int    `json:"open_threads"`
	MergeCommit string `json:"merge_commit,omitempty"`
}

// Commit — what a push stage pushed to the default branch of Repo (origin URL).
type Commit struct {
	Repo   string `json:"repo"`
	SHA    string `json:"sha"`
	Branch string `json:"branch"`
}
