package sources

import (
	"context"
	"slices"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/facts"
	"go.asvdev.tech/herdr-tq/internal/i18n"
)

type (
	PRSource interface {
		Find(ctx context.Context, t facts.WatchTarget) ([]facts.PRFact, error)
	}
	ReleaseSource interface {
		Reset()
		Find(ctx context.Context, t facts.WatchTarget) ([]facts.ReleaseFact, error)
	}
	ImageSource interface {
		Find(ctx context.Context, t facts.WatchTarget) ([]facts.ImageFact, error)
	}
	NoticeSource interface {
		Find(ctx context.Context, t facts.WatchTarget) ([]facts.NoticeFact, error)
	}
	SignalSource interface {
		Find(ctx context.Context, t facts.WatchTarget) ([]facts.SignalFact, error)
	}
)

// Set holds adapters from [adapters]; nil — not configured.
type Set struct {
	PRs      PRSource
	Releases ReleaseSource
	Images   ImageSource
	Notices  NoticeSource
	Signals  SignalSource
	Tracker  *Tracker
	CIDigest func(ctx context.Context, url string) (string, error)
}

// Builtin adapters by kind; anything else is an external command (skills/tq/references/adapters.md).
var builtins = map[string][]string{
	config.AdapterPRs:      {"gitlab", "github"},
	config.AdapterReleases: {"github-deployments"},
}

func Build(cfg config.Config) (Set, error) {
	var s Set
	for kind, a := range cfg.Adapters {
		if len(a.Cmd) > 0 {
			c := Command{Argv: a.Cmd}
			switch kind {
			case config.AdapterPRs:
				s.PRs = CommandPRs{c}
			case config.AdapterReleases:
				s.Releases = CommandReleases{c}
			case config.AdapterImages:
				s.Images = CommandImages{c}
			case config.AdapterNotices:
				s.Notices = CommandNotices{c}
			case config.AdapterSignals:
				s.Signals = CommandSignals{c}
			case config.AdapterTracker:
				s.Tracker = CommandTracker(c)
			case config.AdapterCILog:
				s.CIDigest = CommandCILog(c)
			}
			continue
		}
		if !slices.Contains(builtins[kind], a.Builtin) {
			return s, i18n.Errorf("adapters.%s: no builtin adapter %q — there are %v or a command as a list", kind, a.Builtin, builtins[kind])
		}
		switch a.Builtin {
		case "gitlab":
			s.PRs = NewGitLab(a.Options["host"])
		case "github":
			s.PRs = GitHubPRs{NewGitHub(a.Options["host"], "")}
		case "github-deployments":
			s.Releases = GitHubDeployments{NewGitHub(a.Options["host"], a.Options["environment"])}
		}
	}
	return s, nil
}
