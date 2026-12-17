package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		tag, cur string
		want     bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"v0.10.0", "v0.9.1", true},
		{"v0.1.0", "v0.0.0-20261217101907-894ef7be16c0", true},
		{"v0.1.0", "v0.1.0-rc.1", true},
		{"v0.1.0", "v0.0.0-20261217101907-894ef7be16c0+dirty", false},
		{"v0.1.0", "dev", false},
		{"garbage", "v0.1.0", false},
	} {
		if got := Newer(c.tag, c.cur); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.tag, c.cur, got, c.want)
		}
	}
}

func TestDownloadAndInstall(t *testing.T) {
	name := fmt.Sprintf("tq_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archive := tarGz(t, map[string]string{"LICENSE": "license", "tq": "new binary"})
	sum := sha256.Sum256(archive)
	sums := hex.EncodeToString(sum[:]) + "  " + name + "\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			http.Redirect(w, r, "/tag-page/releases/tag/v0.2.0", http.StatusFound)
		case "/v0.2.0/checksums.txt":
			fmt.Fprint(w, sums)
		case "/v0.2.0/" + name:
			w.Write(archive)
		case "/v0.3.0/checksums.txt":
			fmt.Fprint(w, strings.Repeat("0", 64)+"  "+name+"\n")
		case "/v0.3.0/" + name:
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	latestURL, downloadURL = srv.URL+"/latest", srv.URL

	ctx := context.Background()
	tag, err := Latest(ctx, "v0.1.0")
	if err != nil || tag != "v0.2.0" {
		t.Fatalf("Latest = %q, %v", tag, err)
	}
	if _, err := Download(ctx, "v0.3.0", "v0.1.0"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("a wrong checksum must be refused, got %v", err)
	}
	bin, err := Download(ctx, tag, "v0.1.0")
	if err != nil || string(bin) != "new binary" {
		t.Fatalf("Download = %q, %v", bin, err)
	}

	dir, _ := filepath.EvalSymlinks(t.TempDir())
	real := filepath.Join(dir, "tq")
	os.WriteFile(real, []byte("old"), 0o755)
	link := filepath.Join(dir, "link")
	os.Symlink(real, link)
	path, err := Install(link, bin)
	if err != nil || path != real {
		t.Fatalf("Install = %q, %v; the symlink's target is replaced", path, err)
	}
	got, _ := os.ReadFile(real)
	if st, _ := os.Stat(real); string(got) != "new binary" || st.Mode().Perm() != 0o755 {
		t.Fatalf("installed %q with mode %v", got, st.Mode())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".tq-update-*")); len(left) > 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func tarGz(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))})
		tw.Write([]byte(body))
	}
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

func TestCheckDaily(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			http.Error(w, "offline", http.StatusBadGateway)
			return
		}
		http.Redirect(w, r, "/releases/tag/v0.2.0", http.StatusFound)
	}))
	defer srv.Close()
	latestURL = srv.URL
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	if err := CheckDaily(ctx, dir, "v0.1.0", now); err == nil {
		t.Fatal("a failed check is reported")
	}
	CheckDaily(ctx, dir, "v0.1.0", now.Add(30*time.Minute))
	if calls != 1 || LoadState(dir).Error == "" {
		t.Fatalf("a failed check is kept and not repeated within the hour: %d calls", calls)
	}
	if err := CheckDaily(ctx, dir, "v0.1.0", now.Add(61*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := Available(dir, "v0.1.0"); got != "v0.2.0" || LoadState(dir).Error != "" {
		t.Fatalf("retried after an hour: Available = %q, state %+v", got, LoadState(dir))
	}
	CheckDaily(ctx, dir, "v0.1.0", now.Add(5*time.Hour))
	if calls != 2 {
		t.Fatalf("after a success the next check is a day later: %d calls", calls)
	}
	if Available(dir, "v0.2.0") != "" || Available(dir, "dev") != "" {
		t.Fatal("nothing to offer to the same version or a local build")
	}
}
