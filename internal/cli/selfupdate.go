package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/selfupdate"
)

func (r *runner) updateAvailable() string {
	if !r.cfg.UpdateChecks() {
		return ""
	}
	return selfupdate.Available(r.paths.Data, Version())
}

// selfUpdate puts the latest release in place of this binary and runs tq setup from the new one: the board
// mod and the skill are embedded, so only the new binary installs their new versions.
func selfUpdate(ctx context.Context, stdout, stderr io.Writer) int {
	cur := Version()
	tag, err := selfupdate.Latest(ctx, cur)
	if err != nil {
		fmt.Fprintln(stderr, i18n.T("could not check for a new version: %v", err))
		return 1
	}
	if selfupdate.Local(cur) {
		fmt.Fprintln(stdout, i18n.T("tq %s is a local build, left as is; the latest release is %s", cur, tag))
		return 0
	}
	if !selfupdate.Newer(tag, cur) {
		fmt.Fprintln(stdout, i18n.T("tq %s is the latest version", cur))
		return 0
	}
	fmt.Fprintln(stdout, i18n.T("downloading tq %s…", tag))
	bin, err := selfupdate.Download(ctx, tag, cur)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	path, err := selfupdate.Install(exe, bin)
	if err != nil {
		fmt.Fprintln(stderr, i18n.T("could not replace %s: %v", exe, err))
		return 1
	}
	fmt.Fprintln(stdout, i18n.T("tq %s → %s: %s", cur, tag, path))
	setup := exec.CommandContext(ctx, path, "setup")
	setup.Stdout, setup.Stderr = stdout, stderr
	if err := setup.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
