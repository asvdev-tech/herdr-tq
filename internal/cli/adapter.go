package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/facts"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/sources"
)

// sampleTarget is the task to check an adapter on when none is given: a subtask with a merged PR waits for release.
var sampleTarget = facts.WatchTarget{Key: "PROJ-1", Tickets: []string{"PROJ-1"},
	Subs: []facts.WatchSub{{Suffix: "a", Until: "release_started", Release: "release_started", Phase: "waiting",
		PRs: []facts.PR{{Repo: "team/svc", Number: 12, URL: "https://git.example.com/team/svc/pull/12", State: "merged"}}}},
	Known: map[string]string{"team/svc#12": "merged"}}

// adapterCheck is tq adapter check: the kind adapter's answer for the task, checked against the contract.
func (r *runner) adapterCheck(ctx context.Context, kind, taskKey string) error {
	set, err := sources.Build(r.cfg)
	if err != nil {
		return err
	}
	t := sampleTarget
	if taskKey != "" {
		if t, err = r.watchTarget(ctx, taskKey); err != nil {
			return err
		}
	}
	var got any
	switch kind {
	case config.AdapterPRs:
		if set.PRs == nil {
			return usageErr("adapters.prs is not set")
		}
		var fs []facts.PRFact
		if fs, err = set.PRs.Find(ctx, t); err == nil {
			got, err = fs, sources.CheckPRs(t, fs)
		}
	case config.AdapterReleases:
		if set.Releases == nil {
			return usageErr("adapters.releases is not set")
		}
		var fs []facts.ReleaseFact
		if fs, err = set.Releases.Find(ctx, t); err == nil {
			got, err = fs, sources.CheckReleases(t, fs)
		}
	case config.AdapterImages:
		if set.Images == nil {
			return usageErr("adapters.images is not set")
		}
		var fs []facts.ImageFact
		if fs, err = set.Images.Find(ctx, t); err == nil {
			got, err = fs, sources.CheckImages(t, fs)
		}
	case config.AdapterNotices:
		if set.Notices == nil {
			return usageErr("adapters.notices is not set")
		}
		var fs []facts.NoticeFact
		if fs, err = set.Notices.Find(ctx, t); err == nil {
			got, err = fs, sources.CheckNotices(t, fs)
		}
	case config.AdapterSignals:
		if set.Signals == nil {
			return usageErr("adapters.signals is not set")
		}
		var fs []facts.SignalFact
		if fs, err = set.Signals.Find(ctx, t); err == nil {
			got, err = fs, sources.CheckSignals(t, fs)
		}
	default:
		return usageErr("the fact kind is prs, releases, images, notices or signals")
	}
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(got, "", "  ")
	fmt.Fprintf(r.out, "%s\n✓ %s\n", b, i18n.T("the answer matches the contract"))
	return nil
}

func (r *runner) watchTarget(ctx context.Context, key string) (facts.WatchTarget, error) {
	targets, err := r.app.WatchTargets(ctx)
	if err != nil {
		return facts.WatchTarget{}, err
	}
	for _, t := range targets {
		if t.Key == key {
			return t, nil
		}
	}
	return facts.WatchTarget{}, usageErr("task %s is not watched by the watcher: closed or without subtasks", key)
}
