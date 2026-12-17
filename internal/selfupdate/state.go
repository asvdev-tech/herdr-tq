package selfupdate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// State is the last check for a new release; the board and tq list read it, only the watcher writes it.
type State struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest,omitempty"`
	Error     string    `json:"error,omitempty"` // why the last check failed
}

const (
	stateFile  = "update.json"
	checkEvery = 24 * time.Hour
	retryEvery = time.Hour
)

func LoadState(dataDir string) State {
	var st State
	if b, err := os.ReadFile(filepath.Join(dataDir, stateFile)); err == nil {
		json.Unmarshal(b, &st)
	}
	return st
}

// CheckDaily asks GitHub once a day, and an hour after a failed attempt: an offline laptop must not ask
// on every watcher pass, nor wait a day for one network hiccup.
func CheckDaily(ctx context.Context, dataDir, version string, now time.Time) error {
	st := LoadState(dataDir)
	wait := checkEvery
	if st.Error != "" {
		wait = retryEvery
	}
	if now.Sub(st.CheckedAt) < wait {
		return nil
	}
	st.CheckedAt = now
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tag, err := Latest(ctx, version)
	st.Error = ""
	if err != nil {
		st.Error = err.Error()
	} else {
		st.Latest = tag
	}
	b, _ := json.Marshal(st)
	if werr := os.WriteFile(filepath.Join(dataDir, stateFile), b, 0o644); werr != nil {
		return werr
	}
	return err
}

// Available returns the release to offer instead of version, or "" when there is none.
func Available(dataDir, version string) string {
	if st := LoadState(dataDir); Newer(st.Latest, version) {
		return st.Latest
	}
	return ""
}
