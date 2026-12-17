package cli

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

const launchdLabel = "local.tq.watch"

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
}

// startLaunchd installs a launchd agent running `tq watch tick` every watch.every.
func (r *runner) startLaunchd(self string, env map[string]string, log string) error {
	path, err := plistPath()
	if err != nil {
		return err
	}
	var b bytes.Buffer
	b.WriteString(xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n<plist version=\"1.0\"><dict>\n")
	kv := func(k, v string) { fmt.Fprintf(&b, "<key>%s</key><string>%s</string>\n", k, esc(v)) }
	kv("Label", launchdLabel)
	fmt.Fprintf(&b, "<key>ProgramArguments</key><array><string>%s</string><string>watch</string><string>tick</string></array>\n", esc(self))
	fmt.Fprintf(&b, "<key>StartInterval</key><integer>%d</integer>\n", int(r.cfg.Watch.Every.Seconds()))
	b.WriteString("<key>RunAtLoad</key><true/>\n<key>EnvironmentVariables</key><dict>\n")
	for k, v := range env {
		kv(k, v)
	}
	b.WriteString("</dict>\n")
	kv("StandardOutPath", log)
	kv("StandardErrorPath", log)
	b.WriteString("</dict></plist>\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	launchctl("bootout", domain+"/"+launchdLabel)
	if out, err := launchctl("bootstrap", domain, path); err != nil {
		return fmt.Errorf("launchctl bootstrap: %v: %s", err, out)
	}
	return nil
}

func stopLaunchd() error {
	path, err := plistPath()
	if err != nil {
		return err
	}
	launchctl("bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchdLabel)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// launchctl is replaced in tests: the real one would swap the person's watcher for the test binary.
var launchctl = func(args ...string) ([]byte, error) {
	return exec.Command("launchctl", args...).CombinedOutput()
}

func esc(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}
