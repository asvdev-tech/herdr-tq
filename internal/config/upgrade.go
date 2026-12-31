package config

import (
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// The person's own sections: tq never adds to them, only hints.
var ownSections = map[string]bool{"profiles": true, "routes": true, "checks": true, "adapters": true}

// A reference into an own section is added only if its target exists, or the config would break.
var refs = map[string]string{"default_check": "checks", "default_route": "routes", "default_profile": "profiles"}

// Upgrade adds shared settings missing from the config, each key with the comment above it in the example.
// The person's values and comments stay; own sections only get hints.
func Upgrade(path string) (added, hints []string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var mine map[string]any
	if _, err := toml.Decode(string(raw), &mine); err != nil {
		return nil, nil, i18n.Errorf("config %s: %w", path, err)
	}
	from, _ := mine["example"].(string)
	exampleBody, err := ExampleAt(from)
	if err != nil {
		return nil, nil, err
	}
	text, added, hints, err := upgradeFrom(string(raw), string(exampleBody), nil)
	if err != nil {
		return nil, nil, err
	}
	if from != "" {
		// A package example of an older tq lacks its new settings: those come from the builtin one, but only
		// what the package does not mention at all, as it may leave a setting out on purpose.
		var pkg map[string]any
		if _, err := toml.Decode(string(exampleBody), &pkg); err != nil {
			return nil, nil, err
		}
		var more, moreHints []string
		text, more, moreHints, err = upgradeFrom(text, string(example), func(k toml.Key) bool {
			_, mentioned := pkg[k[0]]
			return !mentioned && !ownSections[k[0]]
		})
		if err != nil {
			return nil, nil, err
		}
		added, hints = append(added, more...), append(hints, moreHints...)
	}
	if len(added) == 0 {
		return nil, hints, nil
	}
	if _, err := toml.Decode(text, &map[string]any{}); err != nil {
		return nil, hints, i18n.Errorf("the config does not parse after the additions — left it as it was: %w", err)
	}
	return added, hints, os.WriteFile(path, []byte(text), 0o644)
}

// upgradeFrom adds to text what example has and text lacks; only, if set, picks the keys to consider.
func upgradeFrom(text, example string, only func(toml.Key) bool) (string, []string, []string, error) {
	var added, hints []string
	var mine, ex map[string]any
	mineMeta, err := toml.Decode(text, &mine)
	if err != nil {
		return text, nil, nil, err
	}
	exMeta, err := toml.Decode(example, &ex)
	if err != nil {
		return text, nil, nil, err
	}
	have := map[string]bool{}
	for _, k := range mineMeta.Keys() {
		have[k.String()] = true
	}
	var tables []string
	for _, k := range exMeta.Keys() {
		key := k.String()
		if have[key] || only != nil && !only(k) {
			continue
		}
		switch {
		case k[0] == "routes" && len(k) == 2 && have["routes"]:
			// A route under a new name changes nothing of mine, so it is added.
			text = insertIntoTable(text, "routes", exampleBlock(example, "routes", k[1]))
			added = append(added, key)
		case k[0] == "checks" && len(k) == 2:
			tables = append(tables, key)
		case ownSections[k[0]]:
			if len(k) == 3 && k[0] == "profiles" && have[k[0]+"."+k[1]] {
				hints = append(hints, i18n.T("the example profile has %s — add it to [%s.%s] if needed", k[2], k[0], k[1]))
			}
		case len(k) == 1 && exMeta.Type(key) != "Hash":
			if section, ok := refs[key]; ok {
				target, _ := ex[key].(string)
				if !have[section+"."+target] {
					hints = append(hints, i18n.T("the example has %s = %q — set your own value if needed", key, target))
					continue
				}
			}
			block := exampleBlock(example, "", k[0])
			text = insertTopLevel(text, block)
			added = append(added, key)
		case len(k) == 1:
			tables = append(tables, k[0])
		case len(k) == 2 && have[k[0]]:
			text = insertIntoTable(text, k[0], exampleBlock(example, k[0], k[1]))
			added = append(added, key)
		}
	}
	if only == nil {
		hints = append(hints, changedRoutes(mine, ex)...)
	}
	for _, t := range tables {
		text = strings.TrimRight(text, "\n") + "\n\n" + exampleTable(example, t) + "\n"
		added = append(added, "["+t+"]")
	}
	return text, added, hints, nil
}

var headerRe = regexp.MustCompile(`(?m)^\[`)

// exampleBlock is the key's line in the example with the comments right above it.
func exampleBlock(example, table, key string) string {
	lines := strings.Split(sectionText(example, table), "\n")
	keyRe := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(key) + `\s*=`)
	for i, l := range lines {
		if !keyRe.MatchString(l) {
			continue
		}
		start := i
		for start > 0 && strings.HasPrefix(strings.TrimSpace(lines[start-1]), "#") {
			start--
		}
		end := i + 1
		for end < len(lines) && strings.HasPrefix(lines[end], " ") { // continuation of a multi-line value
			end++
		}
		if end < len(lines) && strings.TrimSpace(lines[end]) == "]" {
			end++
		}
		return strings.Join(lines[start:end], "\n")
	}
	return ""
}

// exampleTable is the whole example table: header, keys and the comment above the header.
func exampleTable(ex, table string) string {
	h := regexp.MustCompile(`(?m)^\[` + regexp.QuoteMeta(table) + `\]\s*$`).FindStringIndex(ex)
	if h == nil {
		return ""
	}
	start := h[0]
	for {
		prev := strings.LastIndex(ex[:max(start-1, 0)], "\n")
		line := ex[prev+1 : max(start-1, 0)]
		if start == 0 || !strings.HasPrefix(strings.TrimSpace(line), "#") {
			break
		}
		start = prev + 1
	}
	end := len(ex)
	if next := headerRe.FindStringIndex(ex[h[1]:]); next != nil {
		end = h[1] + next[0]
	}
	block := strings.TrimRight(ex[start:end], "\n")
	// Trailing comments belong to the next table of the example.
	lines := strings.Split(block, "\n")
	for len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "#") {
		lines = lines[:len(lines)-1]
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// sectionText: for "" — the top level before the first table.
func sectionText(ex, table string) string {
	if table == "" {
		if h := headerRe.FindStringIndex(ex); h != nil {
			return ex[:h[0]]
		}
		return ex
	}
	h := regexp.MustCompile(`(?m)^\[` + regexp.QuoteMeta(table) + `\]\s*$`).FindStringIndex(ex)
	if h == nil {
		return ""
	}
	rest := ex[h[1]:]
	if next := headerRe.FindStringIndex(rest); next != nil {
		rest = rest[:next[0]]
	}
	return rest
}

// insertTopLevel puts the key before the first table: after it the key would belong to the table.
func insertTopLevel(text, block string) string {
	h := headerRe.FindStringIndex(text)
	if h == nil {
		return strings.TrimRight(text, "\n") + "\n\n" + block + "\n"
	}
	// The comment above the first table belongs to it, so insert above the comment.
	at := h[0]
	for at > 0 {
		prev := strings.LastIndex(text[:at-1], "\n")
		if !strings.HasPrefix(strings.TrimSpace(text[prev+1:at-1]), "#") {
			break
		}
		at = prev + 1
	}
	return text[:at] + block + "\n\n" + text[at:]
}

func insertIntoTable(text, table, block string) string {
	h := regexp.MustCompile(`(?m)^\[` + regexp.QuoteMeta(table) + `\]\s*$`).FindStringIndex(text)
	if h == nil || block == "" {
		return text
	}
	return text[:h[1]] + "\n" + block + text[h[1]:]
}

// changedRoutes hints at stages the example route has and my route of the same name lacks.
func changedRoutes(mine, ex map[string]any) []string {
	stages := func(cfg map[string]any, route string) []string {
		routes, _ := cfg["routes"].(map[string]any)
		var out []string
		switch list := routes[route].(type) {
		case []map[string]any:
			for _, st := range list {
				if name, ok := st["stage"].(string); ok {
					out = append(out, name)
				}
			}
		case []any:
			for _, st := range list {
				if m, ok := st.(map[string]any); ok {
					if name, ok := m["stage"].(string); ok {
						out = append(out, name)
					}
				}
			}
		}
		return out
	}
	exRoutes, _ := ex["routes"].(map[string]any)
	var hints []string
	for route := range exRoutes {
		have := stages(mine, route)
		if have == nil {
			continue
		}
		var missing []string
		for _, st := range stages(ex, route) {
			if !slices.Contains(have, st) {
				missing = append(missing, st)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			hints = append(hints, i18n.T("the example route %s has stages %s — see whether you need them (tq init --example)", route, strings.Join(missing, ", ")))
		}
	}
	slices.Sort(hints)
	return hints
}
