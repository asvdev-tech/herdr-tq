// Package watch is one LLM-free watcher pass: gather facts from external systems and apply them.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"go.asvdev.tech/herdr-tq/internal/app"
	"go.asvdev.tech/herdr-tq/internal/facts"
	"go.asvdev.tech/herdr-tq/internal/i18n"
)

type PRSource interface {
	Find(ctx context.Context, t facts.WatchTarget) ([]facts.PRFact, error)
}

type ImageSource interface {
	Find(ctx context.Context, t facts.WatchTarget) ([]facts.ImageFact, error)
}

type NoticeSource interface {
	Find(ctx context.Context, t facts.WatchTarget) ([]facts.NoticeFact, error)
}

type SignalSource interface {
	Find(ctx context.Context, t facts.WatchTarget) ([]facts.SignalFact, error)
}

type ReleaseSource interface {
	Reset()
	Find(ctx context.Context, t facts.WatchTarget) ([]facts.ReleaseFact, error)
}

// Status of the last pass, shown on the board ("watcher: 3 min ago, no errors").
type Status struct {
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	PRsAt      time.Time `json:"prs_at"` // when PRs were last polled
	Tasks      int       `json:"tasks"`
	Errors     []string  `json:"errors"`
}

type Watcher struct {
	App      *app.App
	PRs      PRSource
	Releases ReleaseSource
	Images   ImageSource
	Notices  NoticeSource
	Signals  SignalSource
	DataDir  string
	Now      func() time.Time
	// PRs are polled no more often than PRsEvery (hosting rate limits); Force — a manual pass polls everything.
	PRsEvery time.Duration
	Force    bool
	// ReleaseTimeout: remind to release this long after the merge; 0 — never.
	ReleaseTimeout time.Duration
}

var ErrBusy error = busy{}

type busy struct{}

func (busy) Error() string { return i18n.T("another watcher pass is still running") }

// Once makes one pass. An error in one task does not stop the others: it goes into the status.
func (w *Watcher) Once(ctx context.Context) (Status, error) {
	unlock, err := lock(filepath.Join(w.DataDir, "watch.lock"))
	if err != nil {
		return Status{}, err
	}
	defer unlock()

	st := Status{StartedAt: w.Now(), Errors: []string{}, PRsAt: w.load().PRsAt}
	targets, err := w.App.WatchTargets(ctx)
	if err != nil {
		return st, err
	}
	st.Tasks = len(targets)
	if w.Force || st.StartedAt.Sub(st.PRsAt) >= w.PRsEvery {
		st.PRsAt = st.StartedAt
		for _, t := range targets {
			if err := w.prs(ctx, t); err != nil {
				st.Errors = append(st.Errors, fmt.Sprintf("%s: %v", t.Key, err))
				if errors.Is(err, facts.ErrAuth) {
					break // without auth the other tasks would fail the same way
				}
			}
		}
		for _, err := range w.App.RefreshTickets(ctx) {
			st.Errors = append(st.Errors, err.Error())
		}
		// Images go on the same infrequent step as PRs: the PR file list comes from the hosting.
		for _, err := range w.images(ctx) {
			st.Errors = append(st.Errors, err.Error())
		}
	}
	// After a merge the subtask already awaits release: re-read to check the release in this same pass.
	if w.Releases != nil {
		w.Releases.Reset()
		if targets, err = w.App.WatchTargets(ctx); err != nil {
			return st, err
		}
		for _, t := range targets {
			if err := w.releases(ctx, t); err != nil {
				st.Errors = append(st.Errors, i18n.T("%s: release: %v", t.Key, err))
			}
		}
	}
	for _, err := range w.notices(ctx) {
		st.Errors = append(st.Errors, err.Error())
	}
	for _, err := range w.signals(ctx) {
		st.Errors = append(st.Errors, err.Error())
	}
	if err := w.App.RemindRelease(ctx, w.ReleaseTimeout); err != nil {
		st.Errors = append(st.Errors, i18n.T("release or image reminder: %v", err))
	}
	if err := w.App.RemindRepo(ctx); err != nil {
		st.Errors = append(st.Errors, i18n.T("subtasks without a repository: %v", err))
	}
	for _, err := range w.App.WatchAgents(ctx) {
		st.Errors = append(st.Errors, err.Error())
	}
	for _, err := range w.App.AdvancePipelines(ctx) {
		st.Errors = append(st.Errors, err.Error())
	}
	st.FinishedAt = w.Now()
	return st, w.save(st)
}

func (w *Watcher) releases(ctx context.Context, t facts.WatchTarget) error {
	facts, err := w.Releases.Find(ctx, t)
	for _, f := range facts {
		if err := w.App.ApplyRelease(ctx, t.TaskID, f); err != nil {
			return err
		}
	}
	return err
}

func (w *Watcher) prs(ctx context.Context, t facts.WatchTarget) error {
	if w.PRs == nil {
		return nil
	}
	// Apply what was found before the source error: one failure (e.g. the tracker) must not hold back other PRs.
	facts, err := w.PRs.Find(ctx, t)
	if aerr := w.App.ApplyPRs(ctx, t.TaskID, facts); aerr != nil {
		return aerr
	}
	if err != nil {
		return fmt.Errorf("PR: %w", err)
	}
	return nil
}

// statusFile is read by tq watch status and the board.
const statusFile = "watch.json"

// LoadStatus: ok = false if there were no passes yet.
func LoadStatus(dataDir string) (st Status, ok bool) {
	b, err := os.ReadFile(filepath.Join(dataDir, statusFile))
	return st, err == nil && json.Unmarshal(b, &st) == nil
}

func (w *Watcher) load() Status {
	st, _ := LoadStatus(w.DataDir)
	return st
}

func (w *Watcher) save(st Status) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(w.DataDir, statusFile)
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// notices go every pass, like releases: an alert should not wait for the infrequent PR step.
func (w *Watcher) notices(ctx context.Context) []error {
	if w.Notices == nil {
		return nil
	}
	targets, err := w.App.WatchTargets(ctx)
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, t := range targets {
		facts, err := w.Notices.Find(ctx, t)
		// After an error the list may be incomplete: then a notice missing from it is not closed.
		if aerr := w.App.ApplyNotices(ctx, t.TaskID, facts, err == nil); aerr != nil {
			err = errors.Join(err, aerr)
		}
		if err != nil {
			errs = append(errs, i18n.Errorf("%s: notices: %w", t.Key, err))
		}
	}
	return errs
}

// signals: the adapter is asked only about tasks with a subtask waiting for a signal.
func (w *Watcher) signals(ctx context.Context) []error {
	if w.Signals == nil {
		return nil
	}
	targets, err := w.App.WatchTargets(ctx)
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, t := range targets {
		if !slices.ContainsFunc(t.Subs, func(s facts.WatchSub) bool { return s.Signal != "" }) {
			continue
		}
		facts, err := w.Signals.Find(ctx, t)
		if aerr := w.App.ApplySignals(ctx, t.TaskID, facts); aerr != nil {
			err = errors.Join(err, aerr)
		}
		if err != nil {
			errs = append(errs, i18n.Errorf("%s: signals: %w", t.Key, err))
		}
	}
	return errs
}

// images: an error in one task does not stop checking the others.
func (w *Watcher) images(ctx context.Context) []error {
	if w.Images == nil {
		return nil
	}
	targets, err := w.App.WatchTargets(ctx) // after PRs the subtask may have just moved to waiting for an image
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, t := range targets {
		facts, err := w.Images.Find(ctx, t)
		if aerr := w.App.ApplyImages(ctx, t.TaskID, facts); aerr != nil {
			err = errors.Join(err, aerr)
		}
		if err != nil {
			errs = append(errs, i18n.Errorf("%s: images: %w", t.Key, err))
		}
	}
	return errs
}
