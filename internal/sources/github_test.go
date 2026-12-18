package sources

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.asvdev.tech/herdr-tq/internal/facts"
)

// fakeGitHub answers gh api by space-joined arguments; graphql by the first argument.
func fakeGitHub(t *testing.T, answers map[string]string) *GitHub {
	return &GitHub{Host: "github.com", Environment: "production",
		API: func(_ context.Context, host string, args ...string) ([]byte, error) {
			key := args[0]
			if a, ok := answers[key]; ok {
				return []byte(a), nil
			}
			return nil, fmt.Errorf("HTTP 404: %s", strings.Join(args, " "))
		},
		Remote: func(_ context.Context, clone string) (string, error) { return "git@github.com:o/svc.git", nil }}
}

func TestGitHubPRs(t *testing.T) {
	g := GitHubPRs{fakeGitHub(t, map[string]string{
		"repos/o/svc/pulls?state=all&head=o%3APROJ-1-a": `[{"number": 5}]`,
		"repos/o/svc/pulls/5":                           `{"html_url": "https://github.com/o/svc/pull/5", "state": "open", "merged": false, "head": {"sha": "aaa"}}`,
		"repos/o/svc/commits/aaa/check-runs?per_page=100": `{"check_runs": [
			{"name": "lint", "status": "completed", "conclusion": "success"},
			{"name": "test", "status": "completed", "conclusion": "failure", "html_url": "https://github.com/o/svc/runs/1"},
			{"name": "e2e", "status": "in_progress"}]}`,
		"graphql": `{"data": {"repository": {"pullRequest": {"mergeable": "CONFLICTING", "mergeStateStatus": "DIRTY", "reviewDecision": "CHANGES_REQUESTED",
			"reviewThreads": {"nodes": [{"isResolved": false}, {"isResolved": true}]}}}}}`,
		"repos/o/lib/pulls/9":                             `{"html_url": "https://github.com/o/lib/pull/9", "state": "closed", "merged": true, "merge_commit_sha": "mmm", "head": {"sha": "bbb"}}`,
		"repos/o/lib/commits/bbb/check-runs?per_page=100": `{"check_runs": [{"name": "test", "status": "completed", "conclusion": "success"}]}`,
	})}
	target := facts.WatchTarget{Subs: []facts.WatchSub{{Suffix: "a", Branch: "PROJ-1-a", Clone: "/c/svc",
		PRs: []facts.PR{{URL: "https://github.com/o/lib/pull/9"}}}}}
	got, err := g.Find(context.Background(), target)
	if err != nil || len(got) != 2 || CheckPRs(target, got) != nil {
		t.Fatalf("%+v %v", got, err)
	}
	lib, svc := got[0], got[1]
	if lib.State != "merged" || lib.MergeCommit != "mmm" || lib.CI != "ok" || lib.Source != "agent" {
		t.Errorf("merged, by link: %+v", lib)
	}
	if svc.State != "open" || svc.CI != "failed" || len(svc.FailedBuilds) != 1 || svc.FailedBuilds[0].Name != "test" || svc.OpenThreads != 1 ||
		!svc.Conflict || svc.Review != "changes" || svc.CanMerge == nil || *svc.CanMerge {
		t.Errorf("open, by branch: %+v", svc)
	}
}

// A rollout counts if the environment commit contains ours (same or ahead); a failed one does not count.
func TestGitHubDeployments(t *testing.T) {
	at := "2026-12-16T10:00:00Z"
	g := GitHubDeployments{fakeGitHub(t, map[string]string{
		"repos/o/svc/deployments?environment=production&per_page=30": `[{"id": 3, "sha": "new"}, {"id": 2, "sha": "mid"}, {"id": 1, "sha": "old"}]`,
		"repos/o/svc/compare/ours...new":                             `{"status": "ahead"}`,
		"repos/o/svc/compare/ours...mid":                             `{"status": "ahead"}`,
		"repos/o/svc/compare/ours...old":                             `{"status": "behind"}`,
		"repos/o/svc/deployments/3/statuses?per_page=1":              `[{"state": "in_progress", "created_at": "` + at + `"}]`,
		"repos/o/svc/deployments/2/statuses?per_page=1":              `[{"state": "success", "created_at": "` + at + `"}]`,
	})}
	sub := facts.WatchSub{Suffix: "a", Until: "release_started", PRs: []facts.PR{{URL: "https://github.com/o/svc/pull/5", State: "merged", MergeCommit: "ours"}}}
	got, err := g.Find(context.Background(), facts.WatchTarget{Subs: []facts.WatchSub{sub}})
	want, _ := time.Parse(time.RFC3339, at)
	if err != nil || len(got) != 1 || !got[0].Started || !got[0].Deployed || got[0].Version != "mid" || !got[0].DeployedAt.Equal(want) {
		t.Fatalf("mid deployed, new still rolling out: %+v %v", got, err)
	}
	sub.PRs = nil
	sub.Commits = []facts.Commit{{Repo: "git@github.com:o/svc.git", SHA: "ours"}}
	if got, err := g.Find(context.Background(), facts.WatchTarget{Subs: []facts.WatchSub{sub}}); err != nil || len(got) != 1 || !got[0].Deployed {
		t.Fatalf("a push without a PR uses the same commit search: %+v %v", got, err)
	}
}

// Only failed rollouts contain the commit: the release failed; an older success containing it wins.
func TestGitHubDeploymentFailed(t *testing.T) {
	answers := map[string]string{
		"repos/o/svc/deployments?environment=production&per_page=30": `[{"id": 2, "sha": "new"}, {"id": 1, "sha": "old"}]`,
		"repos/o/svc/compare/ours...new":                             `{"status": "ahead"}`,
		"repos/o/svc/compare/ours...old":                             `{"status": "behind"}`,
		"repos/o/svc/deployments/2/statuses?per_page=1":              `[{"state": "failure", "created_at": "2026-12-16T10:00:00Z"}]`,
	}
	sub := facts.WatchSub{Suffix: "a", Until: "release_started", PRs: []facts.PR{{URL: "https://github.com/o/svc/pull/5", State: "merged", MergeCommit: "ours"}}}
	target := facts.WatchTarget{Subs: []facts.WatchSub{sub}}
	got, err := GitHubDeployments{fakeGitHub(t, answers)}.Find(context.Background(), target)
	if err != nil || len(got) != 1 || got[0].Started || !got[0].Failed || got[0].Version != "new" || got[0].Failure == "" || CheckReleases(target, got) != nil {
		t.Fatalf("failed: %+v %v", got, err)
	}
	answers["repos/o/svc/compare/ours...old"] = `{"status": "identical"}`
	answers["repos/o/svc/deployments/1/statuses?per_page=1"] = `[{"state": "success", "created_at": "2026-12-15T10:00:00Z"}]`
	got, err = GitHubDeployments{fakeGitHub(t, answers)}.Find(context.Background(), target)
	if err != nil || len(got) != 1 || got[0].Failed || got[0].Failure != "" || !got[0].Deployed {
		t.Fatalf("an older success: %+v %v", got, err)
	}
}
