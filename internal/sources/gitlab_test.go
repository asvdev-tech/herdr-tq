package sources

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.asvdev.tech/herdr-tq/internal/facts"
)

// fakeGitLab answers the REST API by request path; anything else is 404, as on GitLab.
func fakeGitLab(t *testing.T, answers map[string]string) *GitLab {
	return &GitLab{Host: "gitlab.example.com",
		API: func(_ context.Context, host, path string) ([]byte, error) {
			if host != "gitlab.example.com" {
				t.Fatalf("request to the wrong GitLab: %s", host)
			}
			if a, ok := answers[path]; ok {
				return []byte(a), nil
			}
			return nil, fmt.Errorf("404 %s", path)
		},
		Remote: func(_ context.Context, clone string) (string, error) {
			return map[string]string{"/c/svc": "git@gitlab.example.com:team/sub/svc.git", "/c/other": "https://github.com/o/r.git"}[clone], nil
		}}
}

func TestGitLabFindsMRs(t *testing.T) {
	g := fakeGitLab(t, map[string]string{
		"projects/team%2Fsub%2Fsvc/merge_requests?state=all&source_branch=PROJ-1-a": `[{"iid": 7}]`,
		"projects/team%2Fsub%2Fsvc/merge_requests/7": `{"web_url": "https://gitlab.example.com/team/sub/svc/-/merge_requests/7",
			"state": "opened", "sha": "aaa", "head_pipeline": {"id": 55, "status": "failed"}, "has_conflicts": true,
			"detailed_merge_status": "ci_must_pass"}`,
		"projects/team%2Fsub%2Fsvc/merge_requests/7/approvals":       `{"approved_by": [{"user": {"username": "r"}}]}`,
		"projects/team%2Fsub%2Fsvc/pipelines/55/jobs?scope[]=failed": `[{"name": "test", "web_url": "https://gitlab.example.com/j/1"}]`,
		"projects/team%2Fsub%2Fsvc/merge_requests/7/discussions?per_page=100": `[
			{"notes": [{"resolvable": true, "resolved": false}]}, {"notes": [{"resolvable": true, "resolved": true}]},
			{"notes": [{"resolvable": false}]}]`,
		"projects/team%2Fsvc/merge_requests/3": `{"web_url": "u3", "state": "merged", "sha": "bbb", "squash_commit_sha": "ccc"}`,
	})
	target := facts.WatchTarget{Subs: []facts.WatchSub{
		{Suffix: "a", Branch: "PROJ-1-a", Clone: "/c/svc"},
		{Suffix: "b", Branch: "PROJ-1-b", Clone: "/c/other", // not GitLab — the branch is not searched
			PRs: []facts.PR{{URL: "https://gitlab.example.com/team/svc/-/merge_requests/3"}, {URL: "https://gitlab.com/x/y/-/merge_requests/1"}}},
	}}
	got, err := g.Find(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckPRs(target, got); err != nil || len(got) != 2 {
		t.Fatalf("facts: %+v %v", got, err)
	}
	a, b := got[0], got[1]
	if a.Sub != "a" || a.Repo != "team/sub/svc" || a.Number != 7 || a.State != "open" || a.CI != "failed" || a.OpenThreads != 1 ||
		!slices.Equal(a.FailedBuilds, []facts.Build{{Name: "test", URL: "https://gitlab.example.com/j/1"}}) || a.Source != "branch" ||
		!a.Conflict || a.Review != "approved" || a.CanMerge == nil || *a.CanMerge {
		t.Errorf("MR by branch: %+v", a)
	}
	if b.Sub != "b" || b.State != "merged" || b.MergeCommit != "ccc" || b.CI != "none" || b.Source != "agent" {
		t.Errorf("MR by link: %+v", b)
	}
}

// The final commit: the merge commit, else squash, else fast-forward — the MR head.
func TestGitLabMergeCommit(t *testing.T) {
	for want, body := range map[string]string{
		"m": `{"state": "merged", "sha": "h", "merge_commit_sha": "m", "squash_commit_sha": "s"}`,
		"s": `{"state": "merged", "sha": "h", "squash_commit_sha": "s"}`,
		"h": `{"state": "merged", "sha": "h"}`,
	} {
		g := fakeGitLab(t, map[string]string{"projects/t%2Fsvc/merge_requests/1": body})
		got, err := g.Find(context.Background(), facts.WatchTarget{Subs: []facts.WatchSub{{Suffix: "a",
			PRs: []facts.PR{{URL: "https://gitlab.example.com/t/svc/-/merge_requests/1"}}}}})
		if err != nil || got[0].MergeCommit != want {
			t.Errorf("%s: %+v %v", body, got, err)
		}
	}
}

func TestParseRemote(t *testing.T) {
	for remote, want := range map[string]string{
		"git@gitlab.com:team/sub/svc.git":          "gitlab.com team/sub/svc",
		"https://gitlab.com/team/svc.git":          "gitlab.com team/svc",
		"https://oauth2:tok@git.example.com/t/svc": "git.example.com t/svc",
		"ssh://git@git.example.com:2222/t/svc.git": "git.example.com t/svc",
	} {
		host, project, ok := parseRemote(remote)
		if got := host + " " + project; !ok || got != want {
			t.Errorf("%s: %q", remote, got)
		}
	}
	if _, _, ok := parseRemote("/local/path"); ok {
		t.Error("a local path is not a remote repository")
	}
	if strings.Contains(fmt.Sprint(parseRemote("https://oauth2:tok@git.example.com/t/svc")), "tok") {
		t.Error("a token from the URL must not leak into the project path")
	}
}
