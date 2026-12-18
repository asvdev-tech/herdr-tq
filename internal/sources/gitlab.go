package sources

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/facts"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/xexec"
)

// GitLab is the builtin prs adapter: subtask MRs by link (tq link pr) and by branch, via glab api.
// Auth belongs to glab (glab auth login); tq stores no tokens.
type GitLab struct {
	Host string
	// API is a GET to the GitLab REST API; replaced in tests.
	API func(ctx context.Context, host, path string) ([]byte, error)
	// Remote is the origin URL of the subtask clone.
	Remote func(ctx context.Context, clone string) (string, error)
}

func NewGitLab(host string) *GitLab {
	if host == "" {
		host = "gitlab.com"
	}
	return &GitLab{Host: host, API: glabAPI, Remote: originURL}
}

func glabAPI(ctx context.Context, host, path string) ([]byte, error) {
	out, err := xexec.Run(ctx, "", "glab", "api", "--hostname", host, path)
	var xe *xexec.Error
	if errors.As(err, &xe) {
		return nil, fmt.Errorf("glab api %s: %s", path, xe.Msg)
	}
	return out, err
}

func originURL(ctx context.Context, clone string) (string, error) {
	return xexec.Git(ctx, clone, "remote", "get-url", "origin")
}

type mrRef struct {
	project string // full path: group/sub/proj
	iid     int
	sub     string
	source  string
}

func (g *GitLab) Find(ctx context.Context, t facts.WatchTarget) ([]facts.PRFact, error) {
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
			if ref, ok := model.ParsePR(p.URL); ok && ref.Kind == model.HostGitLab && ref.Host == g.Host {
				add(mrRef{ref.RepoPath(), ref.Number, s.Suffix, "agent"})
			}
		}
		if s.Clone == "" || s.Branch == "" {
			continue
		}
		remote, err := g.Remote(ctx, s.Clone)
		if err != nil {
			return nil, i18n.Errorf("%s: clone origin: %w", s.Suffix, err)
		}
		host, project, ok := parseRemote(remote)
		if !ok || host != g.Host {
			continue // the repository is not on this GitLab
		}
		var mrs []struct {
			IID int `json:"iid"`
		}
		path := fmt.Sprintf("projects/%s/merge_requests?state=all&source_branch=%s", url.PathEscape(project), url.QueryEscape(s.Branch))
		if err := g.get(ctx, path, &mrs); err != nil {
			return nil, err
		}
		for _, mr := range mrs {
			add(mrRef{project, mr.IID, s.Suffix, "branch"})
		}
	}
	var out []facts.PRFact
	for _, r := range refs {
		f, err := g.mr(ctx, r)
		if err != nil {
			return out, err
		}
		out = append(out, f)
	}
	return out, nil
}

func (g *GitLab) mr(ctx context.Context, r mrRef) (facts.PRFact, error) {
	base := fmt.Sprintf("projects/%s/merge_requests/%d", url.PathEscape(r.project), r.iid)
	var mr struct {
		WebURL       string `json:"web_url"`
		State        string `json:"state"`
		SHA          string `json:"sha"`
		MergeCommit  string `json:"merge_commit_sha"`
		SquashCommit string `json:"squash_commit_sha"`
		HasConflicts bool   `json:"has_conflicts"`
		MergeStatus  string `json:"detailed_merge_status"`
		Pipeline     *struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		} `json:"head_pipeline"`
	}
	if err := g.get(ctx, base, &mr); err != nil {
		return facts.PRFact{}, err
	}
	f := facts.PRFact{Sub: r.sub, Repo: r.project, Number: r.iid, URL: mr.WebURL, Head: mr.SHA, CI: "none", Source: r.source}
	switch mr.State {
	case "opened":
		f.State = "open"
	case "merged":
		f.State = "merged"
		// Without a merge commit or squash the MR was fast-forwarded: its head itself is in the branch.
		f.MergeCommit = cmp.Or(mr.MergeCommit, mr.SquashCommit, mr.SHA)
	default:
		f.State = "declined"
	}
	if mr.Pipeline != nil {
		f.CI = pipelineCI(mr.Pipeline.Status)
		if f.CI == "failed" {
			var jobs []struct {
				Name   string `json:"name"`
				WebURL string `json:"web_url"`
			}
			path := fmt.Sprintf("projects/%s/pipelines/%d/jobs?scope[]=failed", url.PathEscape(r.project), mr.Pipeline.ID)
			if err := g.get(ctx, path, &jobs); err != nil {
				return f, err
			}
			for _, j := range jobs {
				f.FailedBuilds = append(f.FailedBuilds, facts.Build{Name: j.Name, URL: j.WebURL})
			}
		}
	}
	if f.State != "open" {
		return f, nil
	}
	f.Conflict = mr.HasConflicts
	switch mr.MergeStatus {
	case "mergeable":
		f.CanMerge = new(true)
	case "", "checking", "unchecked", "preparing": // not computed yet
	default:
		f.CanMerge = new(false)
	}
	var approvals struct {
		ApprovedBy []struct{} `json:"approved_by"`
	}
	if err := g.get(ctx, base+"/approvals", &approvals); err != nil {
		return f, err
	}
	switch {
	case mr.MergeStatus == "requested_changes":
		f.Review = "changes"
	case len(approvals.ApprovedBy) > 0:
		f.Review = "approved"
	}
	var discussions []struct {
		Notes []struct {
			Resolvable bool `json:"resolvable"`
			Resolved   bool `json:"resolved"`
		} `json:"notes"`
	}
	if err := g.get(ctx, base+"/discussions?per_page=100", &discussions); err != nil {
		return f, err
	}
	for _, d := range discussions {
		if len(d.Notes) > 0 && d.Notes[0].Resolvable && !d.Notes[0].Resolved {
			f.OpenThreads++
		}
	}
	return f, nil
}

func (g *GitLab) get(ctx context.Context, path string, v any) error {
	raw, err := g.API(ctx, g.Host, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("GitLab %s: %w", path, err)
	}
	return nil
}

// pipelineCI maps a GitLab pipeline status to the fact CI: ok | failed | running | none.
func pipelineCI(status string) string {
	switch status {
	case "success":
		return "ok"
	case "failed":
		return "failed"
	case "created", "waiting_for_resource", "preparing", "pending", "running", "scheduled":
		return "running"
	}
	return "none" // canceled, skipped, manual
}

var (
	scpRemoteRe = regexp.MustCompile(`^[\w.-]+@([^:/]+):(.+?)(?:\.git)?/?$`)
	urlRemoteRe = regexp.MustCompile(`^(?:https?|ssh|git)://(?:[^@/]+@)?([^:/]+)(?::\d+)?/(.+?)(?:\.git)?/?$`)
)

// parseRemote accepts git@host:group/proj.git, https://host/group/proj.git, ssh://git@host:22/….
func parseRemote(remote string) (host, project string, ok bool) {
	for _, re := range []*regexp.Regexp{scpRemoteRe, urlRemoteRe} {
		if m := re.FindStringSubmatch(strings.TrimSpace(remote)); m != nil {
			return m[1], m[2], true
		}
	}
	return "", "", false
}
