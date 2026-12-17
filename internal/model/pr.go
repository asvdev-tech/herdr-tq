package model

import (
	"fmt"
	"regexp"
	"strconv"
)

var (
	prURLRe    = regexp.MustCompile(`/projects/([^/]+)/repos/([^/]+)/pull-requests/(\d+)`)
	gitlabMRRe = regexp.MustCompile(`^https?://([^/]+)/(.+)/([^/]+)/-/merge_requests/(\d+)`)
	githubPRRe = regexp.MustCompile(`^https?://([^/]+)/([^/]+)/([^/]+)/pull/(\d+)`)
)

// Where a PR lives decides which adapter understands it.
const (
	HostBitbucket = "bitbucket"
	HostGitLab    = "gitlab"
	HostGitHub    = "github"
)

// PRRef: Project/Repo are the project and repository in Bitbucket, group (with subgroups) and project in
// GitLab, owner and repository in GitHub.
type PRRef struct {
	Kind, Host    string
	Project, Repo string
	Number        int
}

// RepoPath is "PROJECT/repo", as PRs are stored on the board.
func (r PRRef) RepoPath() string { return r.Project + "/" + r.Repo }

// PRKey is the board key of a PR: "PROJECT/repo#N".
func PRKey(repoPath string, n int) string { return fmt.Sprintf("%s#%d", repoPath, n) }

// ParsePR parses a Bitbucket PR, GitLab MR or GitHub PR link.
func ParsePR(url string) (PRRef, bool) {
	if m := gitlabMRRe.FindStringSubmatch(url); m != nil {
		n, _ := strconv.Atoi(m[4])
		return PRRef{Kind: HostGitLab, Host: m[1], Project: m[2], Repo: m[3], Number: n}, true
	}
	if m := prURLRe.FindStringSubmatch(url); m != nil {
		n, _ := strconv.Atoi(m[3])
		return PRRef{Kind: HostBitbucket, Project: m[1], Repo: m[2], Number: n}, true
	}
	if m := githubPRRe.FindStringSubmatch(url); m != nil {
		n, _ := strconv.Atoi(m[4])
		return PRRef{Kind: HostGitHub, Host: m[1], Project: m[2], Repo: m[3], Number: n}, true
	}
	return PRRef{}, false
}
