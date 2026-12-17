// Package i18n translates what tq says to people and agents. English is the source: a message's English
// format string is its key, catalogs map it to other languages (ru_*.go).
package i18n

import (
	"fmt"
	"strings"
	"sync/atomic"
)

var lang atomic.Value // "en" or a catalog language

func init() { lang.Store("en") }

// SetLanguage switches the language for the rest of the process; unknown languages fall back to English.
func SetLanguage(l string) {
	l = strings.ToLower(strings.TrimSpace(l))
	if _, ok := catalogs[l]; !ok {
		l = "en"
	}
	lang.Store(l)
}

func Language() string { return lang.Load().(string) }

var catalogs = map[string]map[string]string{"ru": {}}

// register adds translations; called from init of catalog files. A duplicate key with another text is a bug.
func register(language string, m map[string]string) {
	c := catalogs[language]
	for k, v := range m {
		if old, ok := c[k]; ok && old != v {
			panic(fmt.Sprintf("i18n: %q translated twice: %q and %q", k, old, v))
		}
		c[k] = v
	}
}

// T is the message in the current language; with args the format is applied as in fmt.Sprintf.
func T(format string, args ...any) string {
	if l := Language(); l != "en" {
		if tr, ok := catalogs[l][format]; ok {
			format = tr
		}
	}
	if len(args) == 0 {
		return format
	}
	return fmt.Sprintf(format, args...)
}

// Errorf is fmt.Errorf with a translated format; %w works as usual.
func Errorf(format string, args ...any) error {
	if l := Language(); l != "en" {
		if tr, ok := catalogs[l][format]; ok {
			format = tr
		}
	}
	return fmt.Errorf(format, args...)
}

// Keys — all keys of a language's catalog; for tests that check coverage.
func Keys(language string) map[string]string { return catalogs[language] }
