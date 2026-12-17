package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// goos picks the scheduler: launchd on macOS, a systemd user timer elsewhere. Tests switch it.
var goos = runtime.GOOS

// startWatch schedules `tq watch tick` every watch.every. PATH is copied from now: the scheduler's own is
// stripped down, and the watcher calls adapters and git.
func (r *runner) startWatch() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	env := map[string]string{"PATH": os.Getenv("PATH")}
	for _, kv := range config.RegistryEnv() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	log := filepath.Join(r.paths.Data, "watch.log")
	if goos == "darwin" {
		err = r.startLaunchd(self, env, log)
	} else {
		err = r.startSystemd(self, env, log)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(r.out, i18n.T("watcher enabled: a pass every %s, PRs every %s; log %s", r.cfg.Watch.Every.Duration, r.cfg.Watch.PRsEvery.Duration, log))
	return nil
}

func (r *runner) stopWatch() error {
	var err error
	if goos == "darwin" {
		err = stopLaunchd()
	} else {
		err = stopSystemd()
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(r.out, i18n.T("watcher disabled"))
	return nil
}

// watchInstalled: the scheduler has tq's job file.
func watchInstalled() bool {
	path, err := plistPath()
	if goos != "darwin" {
		path, err = systemdUnit(".timer")
	}
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}
