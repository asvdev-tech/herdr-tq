package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const systemdName = "tq-watch"

// systemdUnit is where systemd --user looks for units: $XDG_CONFIG_HOME, else ~/.config.
func systemdUnit(ext string) (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", systemdName+ext), nil
}

// startSystemd installs a user timer and the oneshot service it starts. A pass still running when the
// timer fires is not started twice: systemd waits for the oneshot to finish.
func (r *runner) startSystemd(self string, env map[string]string, log string) error {
	service, err := systemdUnit(".service")
	if err != nil {
		return err
	}
	timer, _ := systemdUnit(".timer")
	var s strings.Builder
	fmt.Fprintf(&s, "[Unit]\nDescription=tq watcher pass\n\n[Service]\nType=oneshot\nExecStart=%s watch tick\n", systemdQuote(self))
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&s, "Environment=%s\n", systemdQuote(k+"="+env[k]))
	}
	fmt.Fprintf(&s, "StandardOutput=append:%s\nStandardError=append:%s\n", systemdEscape(log), systemdEscape(log))
	// OnActiveSec starts the first pass; OnUnitActiveSec repeats from the previous one.
	t := fmt.Sprintf("[Unit]\nDescription=tq watcher every %s\n\n[Timer]\nOnActiveSec=10s\nOnUnitActiveSec=%ds\nAccuracySec=5s\n\n[Install]\nWantedBy=timers.target\n",
		r.cfg.Watch.Every.Duration, int(r.cfg.Watch.Every.Seconds()))
	if err := os.MkdirAll(filepath.Dir(service), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(service, []byte(s.String()), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(timer, []byte(t), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", systemdName + ".timer"}, {"restart", systemdName + ".timer"}} {
		if out, err := systemctl(args...); err != nil {
			return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	return nil
}

func stopSystemd() error {
	systemctl("disable", "--now", systemdName+".timer")
	for _, ext := range []string{".timer", ".service"} {
		path, err := systemdUnit(ext)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	systemctl("daemon-reload")
	return nil
}

// systemctl is replaced in tests: the real one would swap the person's watcher for the test binary.
var systemctl = func(args ...string) ([]byte, error) {
	return exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
}

// systemdEscape doubles % (unit specifiers); systemdQuote also wraps a value with spaces or quotes.
func systemdEscape(s string) string { return strings.ReplaceAll(s, "%", "%%") }

func systemdQuote(s string) string {
	s = systemdEscape(s)
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
