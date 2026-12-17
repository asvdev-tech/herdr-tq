// Package selfupdate finds the latest tq release on GitHub and puts its binary in place of the running one.
package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// Replaced in tests.
var (
	latestURL   = "https://github.com/asvdev-tech/herdr-tq/releases/latest"
	downloadURL = "https://github.com/asvdev-tech/herdr-tq/releases/download"
	client      = &http.Client{Timeout: 2 * time.Minute}
)

// Latest returns the tag of the latest release, e.g. "v0.2.0". It reads the redirect to the release page,
// not the GitHub API: the API allows 60 anonymous requests an hour per IP, shared by a whole office.
func Latest(ctx context.Context, version string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, latestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "tq/"+version)
	noFollow := *client
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noFollow.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	_, tag, ok := strings.Cut(resp.Header.Get("Location"), "/releases/tag/")
	if resp.StatusCode != http.StatusFound || !ok || tag == "" {
		return "", i18n.Errorf("unexpected answer from GitHub about the latest release")
	}
	return tag, nil
}

// Local reports a build from a working copy ("dev", "+dirty"): someone's work in progress, not an old release.
func Local(version string) bool {
	return version == "dev" || strings.Contains(version, "+dirty")
}

// Newer reports whether tag is a later version than current; a local build is never behind.
func Newer(tag, current string) bool {
	if Local(current) {
		return false
	}
	a, okA := parse(tag)
	b, okB := parse(current)
	return okA && okB && compare(a, b) > 0
}

// Download fetches the release archive for this platform, checks it against checksums.txt and returns
// the tq binary from it.
func Download(ctx context.Context, tag, version string) ([]byte, error) {
	name := fmt.Sprintf("tq_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	sums, err := get(ctx, downloadURL+"/"+tag+"/checksums.txt", version)
	if err != nil {
		return nil, err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == name {
			want = f[0]
		}
	}
	if want == "" {
		return nil, i18n.Errorf("release %s has no build for %s/%s", tag, runtime.GOOS, runtime.GOARCH)
	}
	archive, err := get(ctx, downloadURL+"/"+tag+"/"+name, version)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(archive)
	if hex.EncodeToString(sum[:]) != want {
		return nil, i18n.Errorf("checksum mismatch for %s", name)
	}
	return binary(archive)
}

// Install writes bin over the file at exe through a rename in the same folder, so a running tq and a
// half-written file are never a problem. Returns the path written.
func Install(exe string, bin []byte) (string, error) {
	path, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tq-update-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}

func get(ctx context.Context, url, version string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tq/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, i18n.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func binary(archive []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, i18n.Errorf("no tq binary in the release archive")
		}
		if err != nil {
			return nil, err
		}
		if h.Name == "tq" {
			return io.ReadAll(tr)
		}
	}
}

type semver struct {
	nums [3]int
	pre  string
}

func parse(v string) (semver, bool) {
	v, ok := strings.CutPrefix(v, "v")
	if !ok {
		return semver{}, false
	}
	v, _, _ = strings.Cut(v, "+")
	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var s semver
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return semver{}, false
		}
		s.nums[i] = n
	}
	s.pre = pre
	return s, true
}

// compare orders versions; a pre-release (go install's v0.0.0-<date>-<commit> too) is before its release.
func compare(a, b semver) int {
	for i := range a.nums {
		if a.nums[i] != b.nums[i] {
			return a.nums[i] - b.nums[i]
		}
	}
	switch {
	case a.pre == b.pre:
		return 0
	case a.pre == "":
		return 1
	case b.pre == "":
		return -1
	}
	return strings.Compare(a.pre, b.pre)
}
