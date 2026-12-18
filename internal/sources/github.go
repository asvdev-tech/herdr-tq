package sources

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/facts"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/xexec"
)

// GitHub provides builtin adapters github (prs) and github-deployments (releases) via gh api.
// Auth belongs to gh (gh auth login); tq stores no tokens.
type GitHub struct {
	Host string
	// Environment is the Deployments environment whose rollout counts as a release.
	Environment string
	// API is gh api with arguments; replaced in tests.
	API    func(ctx context.Context, host string, args ...string) ([]byte, error)
	Remote func(ctx context.Context, clone string) (string, error)
}

func NewGitHub(host, environment string) *GitHub {
	if host == "" {
		host = "github.com"
	}
	if environment == "" {
		environment = "production"
	}
	return &GitHub{Host: host, Environment: environment, API: ghAPI, Remote: originURL}
}

func ghAPI(ctx context.Context, host string, args ...string) ([]byte, error) {
	out, err := xexec.Run(ctx, "", "gh", append([]string{"api", "--hostname", host}, args...)...)
	var xe *xexec.Error
	if errors.As(err, &xe) {
		return nil, fmt.Errorf("gh api %s: %s", strings.Join(args, " "), xe.Msg)
	}
	return out, err
}

func (g *GitHub) get(ctx context.Context, v any, args ...string) error {
	raw, err := g.API(ctx, g.Host, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("GitHub %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// repoOf is "owner/repo" of the subtask clone if its origin is on this GitHub.
func (g *GitHub) repoOf(ctx context.Context, clone string) (string, bool, error) {
	if clone == "" {
		return "", false, nil
	}
	remote, err := g.Remote(ctx, clone)
	if err != nil {
		return "", false, err
	}
	host, project, ok := parseRemote(remote)
	return project, ok && host == g.Host && strings.Count(project, "/") == 1, nil
}

// GitHubPRs is the prs adapter: subtask PRs by link and by branch.
type GitHubPRs struct{ *GitHub }

func (g GitHubPRs) Find(ctx context.Context, t facts.WatchTarget) ([]facts.PRFact, error) {
	var refs []mrRef
	seen := map[string]bool{}
	add := func(r mrRef) {
		if k := model.PRKey(r.project, r.iid); !seen[k] {
			seen[k] = true
			refs = append(refs, r)
		}
	}
	for _, s := range t.Subs {
		for _, p := range s.PRs {
			if ref, ok := model.ParsePR(p.URL); ok && ref.Kind == model.HostGitHub && ref.Host == g.Host {
				add(mrRef{ref.RepoPath(), ref.Number, s.Suffix, "agent"})
			}
		}
		repo, ok, err := g.repoOf(ctx, s.Clone)
		if err != nil {
			return nil, i18n.Errorf("%s: clone origin: %w", s.Suffix, err)
		}
		if !ok || s.Branch == "" {
			continue
		}
		owner, _, _ := strings.Cut(repo, "/")
		var prs []struct {
			Number int `json:"number"`
		}
		if err := g.get(ctx, &prs, fmt.Sprintf("repos/%s/pulls?state=all&head=%s", repo, url.QueryEscape(owner+":"+s.Branch))); err != nil {
			return nil, err
		}
		for _, p := range prs {
			add(mrRef{repo, p.Number, s.Suffix, "branch"})
		}
	}
	var out []facts.PRFact
	for _, r := range refs {
		f, err := g.pr(ctx, r)
		if err != nil {
			return out, err
		}
		out = append(out, f)
	}
	return out, nil
}

func (g GitHubPRs) pr(ctx context.Context, r mrRef) (facts.PRFact, error) {
	var pr struct {
		HTMLURL     string `json:"html_url"`
		State       string `json:"state"`
		Merged      bool   `json:"merged"`
		MergeCommit string `json:"merge_commit_sha"`
		Head        struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := g.get(ctx, &pr, fmt.Sprintf("repos/%s/pulls/%d", r.project, r.iid)); err != nil {
		return facts.PRFact{}, err
	}
	f := facts.PRFact{Sub: r.sub, Repo: r.project, Number: r.iid, URL: pr.HTMLURL, Head: pr.Head.SHA, CI: "none", Source: r.source}
	switch {
	case pr.State == "open":
		f.State = "open"
	case pr.Merged:
		f.State, f.MergeCommit = "merged", pr.MergeCommit
	default:
		f.State = "declined"
	}
	var checks struct {
		Runs []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
		} `json:"check_runs"`
	}
	if err := g.get(ctx, &checks, fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=100", r.project, pr.Head.SHA)); err != nil {
		return f, err
	}
	running := false
	for _, c := range checks.Runs {
		switch {
		case c.Status != "completed":
			running = true
		case c.Conclusion == "failure" || c.Conclusion == "timed_out" || c.Conclusion == "startup_failure":
			f.FailedBuilds = append(f.FailedBuilds, facts.Build{Name: c.Name, URL: c.HTMLURL})
		}
	}
	switch {
	case len(f.FailedBuilds) > 0:
		f.CI = "failed"
	case running:
		f.CI = "running"
	case len(checks.Runs) > 0:
		f.CI = "ok"
	}
	if f.State != "open" {
		return f, nil
	}
	owner, name, _ := strings.Cut(r.project, "/")
	var threads struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					Mergeable        string `json:"mergeable"`
					MergeStateStatus string `json:"mergeStateStatus"`
					ReviewDecision   string `json:"reviewDecision"`
					ReviewThreads    struct {
						Nodes []struct {
							IsResolved bool `json:"isResolved"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := g.get(ctx, &threads, "graphql", "-f", "query="+reviewThreadsQuery,
		"-F", "owner="+owner, "-F", "name="+name, "-F", fmt.Sprintf("number=%d", r.iid)); err != nil {
		return f, err
	}
	gql := threads.Data.Repository.PullRequest
	for _, n := range gql.ReviewThreads.Nodes {
		if !n.IsResolved {
			f.OpenThreads++
		}
	}
	f.Conflict = gql.Mergeable == "CONFLICTING"
	// UNSTABLE: only non-required checks fail, GitHub still merges; UNKNOWN: not computed yet.
	switch gql.MergeStateStatus {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE":
		f.CanMerge = new(true)
	case "BLOCKED", "BEHIND", "DIRTY", "DRAFT":
		f.CanMerge = new(false)
	}
	switch gql.ReviewDecision {
	case "APPROVED":
		f.Review = "approved"
	case "CHANGES_REQUESTED":
		f.Review = "changes"
	}
	return f, nil
}

func short(sha string) string { return sha[:min(9, len(sha))] }

const reviewThreadsQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { mergeable mergeStateStatus reviewDecision reviewThreads(first: 100) { nodes { isResolved } } } }
}`

// GitHubDeployments is the releases adapter: a rollout to a Deployments environment (usually from Actions)
// whose commit contains the PR's final commit or the push stage's push.
type GitHubDeployments struct{ *GitHub }

func (GitHubDeployments) Reset() {}

// deploymentsLimit: ours is among the recent rollouts.
const deploymentsLimit = 30

func (g GitHubDeployments) Find(ctx context.Context, t facts.WatchTarget) ([]facts.ReleaseFact, error) {
	var out []facts.ReleaseFact
	for _, s := range t.Subs {
		wantDeploy := s.StartAfter == model.StartAfterReleaseDeployed && s.Phase == model.PhaseWaiting
		if !model.Waits[s.Until].Release && !wantDeploy {
			continue
		}
		landed := g.landed(s)
		if len(landed) == 0 {
			continue
		}
		f := facts.ReleaseFact{Sub: s.Suffix, Started: true, Deployed: true}
		for _, l := range landed {
			r, err := g.release(ctx, l[0], l[1])
			if err != nil {
				return out, fmt.Errorf("%s: %w", s.Suffix, err)
			}
			f.Started, f.Deployed = f.Started && r.Started, f.Deployed && r.Deployed
			f.Failed, f.Failure = f.Failed || r.Failed, cmp.Or(f.Failure, r.Failure)
			f.Version = cmp.Or(r.Version, f.Version)
			if r.DeployedAt.After(f.DeployedAt) {
				f.DeployedAt = r.DeployedAt
			}
		}
		if !f.Deployed {
			f.DeployedAt = time.Time{}
		}
		out = append(out, f)
	}
	return out, nil
}

// landed: (repo, commit) pairs the subtask code landed in the default branch of this GitHub with.
func (g GitHubDeployments) landed(s facts.WatchSub) [][2]string {
	var out [][2]string
	for _, p := range s.PRs {
		if ref, ok := model.ParsePR(p.URL); ok && ref.Kind == model.HostGitHub && ref.Host == g.Host && p.State == "merged" && p.MergeCommit != "" {
			out = append(out, [2]string{ref.RepoPath(), p.MergeCommit})
		}
	}
	for _, c := range s.Commits {
		if host, project, ok := parseRemote(c.Repo); ok && host == g.Host {
			out = append(out, [2]string{project, c.SHA})
		}
	}
	return out
}

// release walks rollouts newest first: started if a non-failed one contains the commit, deployed if
// such a one succeeded, failed if the only ones containing it failed.
func (g GitHubDeployments) release(ctx context.Context, repo, commit string) (facts.ReleaseFact, error) {
	var f facts.ReleaseFact
	var deps []struct {
		ID  int64  `json:"id"`
		SHA string `json:"sha"`
	}
	if err := g.get(ctx, &deps, fmt.Sprintf("repos/%s/deployments?environment=%s&per_page=%d", repo, url.QueryEscape(g.Environment), deploymentsLimit)); err != nil {
		return f, err
	}
	failed := ""
	for _, d := range deps {
		if ok, err := g.contains(ctx, repo, commit, d.SHA); err != nil || !ok {
			if err != nil {
				return f, err
			}
			continue
		}
		var statuses []struct {
			State     string    `json:"state"`
			CreatedAt time.Time `json:"created_at"`
		}
		if err := g.get(ctx, &statuses, fmt.Sprintf("repos/%s/deployments/%d/statuses?per_page=1", repo, d.ID)); err != nil {
			return f, err
		}
		state := ""
		if len(statuses) > 0 {
			state = statuses[0].State
		}
		if state == "failure" || state == "error" {
			if !f.Started && failed == "" {
				failed = short(d.SHA)
				f.Failure = i18n.T("rollout of %s to %s ended with %s", failed, g.Environment, state)
			}
			continue
		}
		if !f.Started {
			f.Started, f.Version = true, short(d.SHA)
		}
		if state == "success" || state == "inactive" { // inactive — a successful rollout superseded by the next
			f.Deployed, f.Version, f.DeployedAt = true, short(d.SHA), statuses[0].CreatedAt
			break
		}
	}
	if f.Started {
		f.Failure = ""
	} else if failed != "" {
		f.Failed, f.Version = true, failed
	}
	return f, nil
}

// contains: commit is in the rollout's history — commit...deployed compares with no "behind".
func (g GitHubDeployments) contains(ctx context.Context, repo, commit, deployed string) (bool, error) {
	if commit == deployed {
		return true, nil
	}
	var cmp struct {
		Status string `json:"status"`
	}
	if err := g.get(ctx, &cmp, fmt.Sprintf("repos/%s/compare/%s...%s", repo, commit, deployed)); err != nil {
		return false, err
	}
	return cmp.Status == "ahead" || cmp.Status == "identical", nil
}
