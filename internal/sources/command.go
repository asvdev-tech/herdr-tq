package sources

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/facts"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
	"go.asvdev.tech/herdr-tq/internal/xexec"
)

// Command is an external adapter (skills/tq/references/adapters.md): the task on stdin, facts as a JSON array on stdout.
type Command struct {
	Argv []string
}

func (c Command) call(ctx context.Context, t facts.WatchTarget, out any) error {
	return c.request(ctx, t, out)
}

// partialExit marks a partial answer: facts on stdout are usable, stderr says what failed.
const partialExit = 3

// authExit means "login needed": the adapter would answer the same for any task.
const authExit = 4

func (c Command) request(ctx context.Context, req, out any) error {
	in, err := json.Marshal(req)
	if err != nil {
		return err
	}
	raw, err := xexec.RunInput(ctx, "", in, c.Argv[0], c.Argv[1:]...)
	var xe *xexec.Error
	if errors.As(err, &xe) {
		failed := i18n.Errorf("adapter %s: %s", c.Argv[0], xe.Msg)
		if xe.Code == partialExit && json.Unmarshal(xe.Stdout, out) == nil {
			return &partial{failed}
		}
		if xe.Code == authExit {
			return fmt.Errorf("%w: %w", facts.ErrAuth, failed)
		}
		return failed
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return i18n.Errorf("adapter %s: the response breaks the contract: %w", c.Argv[0], err)
	}
	return nil
}

// partial: the facts were read and can be applied despite the error.
type partial struct{ error }

func (p *partial) Unwrap() error { return p.error }

// kept: the call error and whether the facts read are usable.
func kept(err error) (usable bool, _ error) {
	var p *partial
	return err == nil || errors.As(err, &p), err
}

type CommandPRs struct{ Command }

// prAnswer: adapters written for v0.1.5 send the findings as ai_findings.
type prAnswer struct {
	facts.PRFact
	OldFindings int `json:"ai_findings"`
}

func (c CommandPRs) Find(ctx context.Context, t facts.WatchTarget) ([]facts.PRFact, error) {
	var answer []prAnswer
	usable, err := kept(c.call(ctx, t, &answer))
	if !usable {
		return nil, err
	}
	fs := make([]facts.PRFact, len(answer))
	for i, a := range answer {
		fs[i] = a.PRFact
		fs[i].Source = cmp.Or(fs[i].Source, "adapter")
		fs[i].AutoReviewFindings = cmp.Or(fs[i].AutoReviewFindings, a.OldFindings)
	}
	if cerr := CheckPRs(t, fs); cerr != nil {
		return nil, cerr
	}
	return fs, err
}

type CommandReleases struct{ Command }

func (CommandReleases) Reset() {}

func (c CommandReleases) Find(ctx context.Context, t facts.WatchTarget) ([]facts.ReleaseFact, error) {
	var fs []facts.ReleaseFact
	usable, err := kept(c.call(ctx, t, &fs))
	if !usable {
		return nil, err
	}
	if cerr := CheckReleases(t, fs); cerr != nil {
		return nil, cerr
	}
	return fs, err
}

type CommandNotices struct{ Command }

func (c CommandNotices) Find(ctx context.Context, t facts.WatchTarget) ([]facts.NoticeFact, error) {
	var fs []facts.NoticeFact
	usable, err := kept(c.call(ctx, t, &fs))
	if !usable {
		return nil, err
	}
	if cerr := CheckNotices(t, fs); cerr != nil {
		return nil, cerr
	}
	return fs, err
}

type CommandSignals struct{ Command }

func (c CommandSignals) Find(ctx context.Context, t facts.WatchTarget) ([]facts.SignalFact, error) {
	var fs []facts.SignalFact
	usable, err := kept(c.call(ctx, t, &fs))
	if !usable {
		return nil, err
	}
	if cerr := CheckSignals(t, fs); cerr != nil {
		return nil, cerr
	}
	return fs, err
}

type CommandImages struct{ Command }

func (c CommandImages) Find(ctx context.Context, t facts.WatchTarget) ([]facts.ImageFact, error) {
	var fs []facts.ImageFact
	usable, err := kept(c.call(ctx, t, &fs))
	if !usable {
		return nil, err
	}
	if cerr := CheckImages(t, fs); cerr != nil {
		return nil, cerr
	}
	return fs, err
}

// CheckPRs and its siblings check an adapter answer against the contract: a bad fact must not move subtasks.
func CheckPRs(t facts.WatchTarget, fs []facts.PRFact) error {
	for _, f := range fs {
		switch {
		case f.Sub != "" && !hasSub(t, f.Sub):
			return i18n.Errorf("PR %s: no subtask %q", f.URL, f.Sub)
		case f.Repo == "" || f.Number <= 0 || f.URL == "":
			return i18n.Errorf("PR without repo, number or url: %+v", f)
		case !slices.Contains([]string{"open", "merged", "declined"}, f.State):
			return i18n.Errorf("PR %s: state %q — expected open, merged or declined", f.URL, f.State)
		case !slices.Contains([]string{"ok", "failed", "running", "none"}, f.CI):
			return i18n.Errorf("PR %s: ci %q — expected ok, failed, running or none", f.URL, f.CI)
		case !slices.Contains([]string{"", "approved", "changes"}, f.Review):
			return i18n.Errorf("PR %s: review %q — expected approved, changes or empty", f.URL, f.Review)
		}
	}
	return nil
}

func CheckReleases(t facts.WatchTarget, fs []facts.ReleaseFact) error {
	for _, f := range fs {
		switch {
		case !hasSub(t, f.Sub):
			return i18n.Errorf("release: no subtask %q", f.Sub)
		case f.Deployed && !f.Started:
			return i18n.Errorf("release %s: deployed but not started", f.Sub)
		case f.Deployed && f.Failed:
			return i18n.Errorf("release %s: both deployed and failed", f.Sub)
		}
	}
	return nil
}

func CheckImages(t facts.WatchTarget, fs []facts.ImageFact) error {
	for _, f := range fs {
		if !hasSub(t, f.Sub) {
			return i18n.Errorf("images: no subtask %q", f.Sub)
		}
		for _, m := range f.Missing {
			if !slices.Contains(f.Images, m) {
				return i18n.Errorf("images %s: %s is not among images", f.Sub, m)
			}
		}
	}
	return nil
}

func CheckNotices(t facts.WatchTarget, fs []facts.NoticeFact) error {
	for _, f := range fs {
		switch _, known := model.NoticeKind(f.Tone); {
		case f.Sub != "" && !hasSub(t, f.Sub):
			return i18n.Errorf("notice %s: no subtask %q", f.Key, f.Sub)
		case f.Key == "" || strings.TrimSpace(f.Text) == "":
			return i18n.Errorf("notice without key or text: %+v", f)
		case !known:
			return i18n.Errorf("notice %s: tone %q — expected broken, answer or ok", f.Key, f.Tone)
		}
	}
	return nil
}

func hasSub(t facts.WatchTarget, suffix string) bool {
	return slices.ContainsFunc(t.Subs, func(s facts.WatchSub) bool { return s.Suffix == suffix })
}

// Tracker is the issue tracker (skills/tq/references/adapters.md): stdin gets {"op": "issue"|"status"|"transition", "key", …}.
type Tracker struct {
	Issue      func(ctx context.Context, key string) (summary, description string, err error)
	Status     func(ctx context.Context, key string) (string, error)
	Transition func(ctx context.Context, key, name, resolution string) (moved bool, err error)
}

func CommandTracker(c Command) *Tracker {
	type req struct {
		Op         string `json:"op"`
		Key        string `json:"key"`
		Transition string `json:"transition,omitempty"`
		Resolution string `json:"resolution,omitempty"`
	}
	return &Tracker{
		Issue: func(ctx context.Context, key string) (string, string, error) {
			var v struct{ Summary, Description string }
			err := c.request(ctx, req{Op: "issue", Key: key}, &v)
			return v.Summary, v.Description, err
		},
		Status: func(ctx context.Context, key string) (string, error) {
			var v struct{ Status string }
			if err := c.request(ctx, req{Op: "status", Key: key}, &v); err != nil {
				return "", err
			}
			if v.Status == "" {
				return "", i18n.Errorf("adapter %s: empty status for %s", c.Argv[0], key)
			}
			return v.Status, nil
		},
		Transition: func(ctx context.Context, key, name, resolution string) (bool, error) {
			var v struct{ Moved bool }
			err := c.request(ctx, req{Op: "transition", Key: key, Transition: name, Resolution: resolution}, &v)
			return v.Moved, err
		},
	}
}

// CommandCILog summarizes a failed build: {"url"} on stdin, {"digest"} on stdout.
func CommandCILog(c Command) func(ctx context.Context, url string) (string, error) {
	return func(ctx context.Context, url string) (string, error) {
		var v struct{ Digest string }
		err := c.request(ctx, map[string]string{"url": url}, &v)
		return v.Digest, err
	}
}

func CheckSignals(t facts.WatchTarget, fs []facts.SignalFact) error {
	for _, f := range fs {
		switch {
		case !hasSub(t, f.Sub):
			return i18n.Errorf("signal %s: no subtask %q", f.Name, f.Sub)
		case f.Name == "":
			return i18n.Errorf("signal without name: %+v", f)
		case f.Done == f.Failed:
			return i18n.Errorf("signal %s: exactly one of done and failed", f.Name)
		}
	}
	return nil
}
