package cli

import (
	"context"
	"fmt"
	"time"

	"go.asvdev.tech/herdr-tq/internal/app"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/selfupdate"
	"go.asvdev.tech/herdr-tq/internal/sources"
	"go.asvdev.tech/herdr-tq/internal/watch"
)

// watchCmd without an argument is a manual pass that polls everything at once; tick is launchd's scheduled pass.
func (r *runner) watchCmd(ctx context.Context, pos []string) error {
	sub := ""
	if len(pos) > 0 {
		sub = pos[0]
	}
	switch sub {
	case "":
		return r.watchOnce(ctx, true)
	case "tick":
		if r.cfg.UpdateChecks() {
			selfupdate.CheckDaily(ctx, r.paths.Data, Version(), r.now()) // best effort: tq selfupdate reports errors
		}
		return r.watchOnce(ctx, false)
	case "start":
		return r.startWatch()
	case "stop":
		return r.stopWatch()
	case "status":
		return r.watchStatus()
	}
	return usageError("tq watch [start|stop|status]")
}

func (r *runner) watchOnce(ctx context.Context, force bool) error {
	if d := r.cfg.Watch.PassTimeout.Duration; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	wa := app.New(r.cfg, r.st, "watcher")
	wa.Runtime = r.app.Runtime
	w := &watch.Watcher{
		App:            wa,
		DataDir:        r.paths.Data,
		Now:            r.now,
		PRsEvery:       r.cfg.Watch.PRsEvery.Duration,
		ReleaseTimeout: r.cfg.Watch.ReleaseTimeout.Duration,
		Force:          force,
	}
	set, err := sources.Build(r.cfg)
	if err != nil {
		return err
	}
	w.PRs, w.Releases, w.Images, w.Notices, w.Signals = set.PRs, set.Releases, set.Images, set.Notices, set.Signals
	st, err := w.Once(ctx)
	if err == watch.ErrBusy && !force {
		return nil // the previous scheduled pass is still running, which is fine
	}
	if err != nil {
		return err
	}
	if r.json {
		r.print(st)
		return nil
	}
	fmt.Fprintf(r.out, "%s  %s\n", st.FinishedAt.Local().Format("15:04:05"), i18n.T("tasks: %d, errors: %d, %s", st.Tasks, len(st.Errors), st.FinishedAt.Sub(st.StartedAt).Round(time.Second)))
	for _, e := range st.Errors {
		fmt.Fprintln(r.out, "  ", e)
	}
	return nil
}

func (r *runner) watchStatus() error {
	running := watchInstalled()
	st, seen := watch.LoadStatus(r.paths.Data)
	if r.json {
		r.print(map[string]any{"running": running, "last": st})
		return nil
	}
	if running {
		fmt.Fprintln(r.out, i18n.T("watcher enabled: a pass every %s, PRs every %s", r.cfg.Watch.Every.Duration, r.cfg.Watch.PRsEvery.Duration))
	} else {
		fmt.Fprintln(r.out, i18n.T("watcher disabled: tq watch start"))
	}
	if seen {
		fmt.Fprintln(r.out, i18n.T("last pass: %s, tasks %d, errors %d", st.FinishedAt.Local().Format("02.01 15:04:05"), st.Tasks, len(st.Errors)))
		for _, e := range st.Errors {
			fmt.Fprintln(r.out, "  ", e)
		}
	}
	return nil
}
