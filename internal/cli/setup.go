package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	herdrapp "go.asvdev.tech/herdr-tq/herdr-app"
	"go.asvdev.tech/herdr-tq/internal/config"
	"go.asvdev.tech/herdr-tq/internal/editor"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/skills"
)

// runSetup is a repeatable install: config (if missing), board mod in Herdr app, environment checks.
// Tuning the config to the person is the tq skill's job; the caller enables the watcher.
func runSetup(paths config.Paths, from string, out *strings.Builder) (ok bool) {
	ok = true
	line := func(good bool, msg string) {
		mark := "✓"
		if !good {
			mark, ok = "✗", false
		}
		fmt.Fprintf(out, "%s %s\n", mark, msg)
	}

	created, err := config.Init(paths.Config, false, from)
	switch {
	case err != nil:
		line(false, i18n.T("config: %v", err))
	case created:
		line(true, i18n.T("config created: %s", paths.Config))
	default:
		if from != "" {
			line(false, i18n.T("--from: the config already exists (%s) — the example is set by the example key in it", paths.Config))
		}
		added, hints, err := config.Upgrade(paths.Config)
		switch {
		case err != nil:
			line(false, i18n.T("config: %v", err))
		case len(added) > 0:
			line(true, i18n.T("config: new settings added — %s", strings.Join(added, ", ")))
		default:
			line(true, i18n.T("config already exists: %s", paths.Config))
		}
		printHints(out, hints)
	}

	_, err = exec.LookPath("git")
	line(err == nil, i18n.T("git in PATH"))

	warn := func(msg string) { fmt.Fprintf(out, "! %s\n", msg) }
	home, _ := os.UserHomeDir()
	if omzPrompt(home) {
		warn(i18n.T("oh-my-zsh asks about updating when the shell starts — an agent in a tab will get stuck on this question.\n" +
			"  In ~/.zshrc the line zstyle ':omz:update' mode auto must come before source $ZSH/oh-my-zsh.sh"))
	}
	if cfg, err := config.Load(paths.Config); err == nil {
		if len(cfg.Adapters) == 0 {
			warn(i18n.T("no adapters ([adapters]): the watcher follows only agents, you move the stages after the PR — ~/.agents/skills/tq/references/adapters.md"))
		}
		for _, kind := range slices.Sorted(maps.Keys(cfg.Adapters)) {
			a := cfg.Adapters[kind]
			if len(a.Cmd) == 0 {
				continue
			}
			_, err := exec.LookPath(config.Expand(a.Cmd[0]))
			line(err == nil, i18n.T("adapter %s: %s", kind, strings.Join(a.Cmd, " ")))
		}
		for _, h := range agentHints(cfg) {
			warn(h)
		}
		dir := config.Expand(cfg.WorktreesDir)
		if usesAgent(cfg, "codex") && !codexTrusts(home, dir) {
			warn(i18n.T("Codex does not trust %s — the Codex agent will ask about trust in every worktree.\n"+
				"  Add to ~/.codex/config.toml: [projects.%q] trust_level = \"trusted\"", dir, dir))
		}
		if hint := editorHint(cfg); hint != "" {
			warn(hint)
		}
		if missing := missingSkills(cfg, home); len(missing) > 0 {
			warn(i18n.T("skills from the config were not found in ~/.agents/skills and ~/.claude/skills: %s — the agent will not load them.\n"+
				"  A typo in the name or the skill is not installed yet; if it is in a repository or a plugin, all is fine",
				strings.Join(missing, ", ")))
		}
		if usesAgent(cfg, "claude") {
			fmt.Fprintln(out, i18n.T("  Worktrees of clones Claude already trusts are marked trusted; for another clone:\n"+
				"  tq sub update <subtask> --repo <path to clone> --trust"))
		}
	}

	names, err := installSkills()
	if err != nil {
		line(false, i18n.T("skills: %v", err))
	} else {
		line(true, i18n.T("skills: %s", strings.Join(names, ", ")))
	}

	if bin, err := recordBinPath(); err != nil {
		line(false, i18n.T("board: could not record where tq is: %v", err))
	} else {
		line(true, i18n.T("the board runs %s", bin))
	}

	dest, linked, note, err := installMod()
	switch {
	case err != nil:
		line(false, i18n.T("board mod: %v", err))
	case linked:
		line(true, i18n.T("board mod is a symlink to the sources, leaving it alone: %s", dest))
	case note != "":
		line(true, i18n.T("board mod installed: %s; %s", dest, note))
	default:
		line(true, i18n.T("board mod installed: %s — %s opens it over any space", dest, boardKey))
	}
	return ok
}

// missingSkills are the config's own skills and addons that are not installed; setup installs tq's skills itself.
func missingSkills(cfg config.Config, home string) []string {
	var names []string
	for _, addons := range cfg.SkillAddons {
		names = append(names, addons...)
	}
	for _, p := range cfg.Profiles {
		names = append(names, slices.Collect(maps.Values(p.Skills))...)
		for _, addons := range p.SkillAddons {
			names = append(names, addons...)
		}
	}
	ours, _ := fs.ReadDir(skills.FS, ".")
	var out []string
	for _, n := range names {
		if n == "" || strings.ContainsAny(n, ":/") || slices.Contains(out, n) ||
			slices.ContainsFunc(ours, func(e fs.DirEntry) bool { return e.Name() == n }) {
			continue
		}
		found := false
		for _, dir := range []string{".agents", ".claude"} {
			if _, err := os.Stat(filepath.Join(home, dir, "skills", n, "SKILL.md")); err == nil {
				found = true
			}
		}
		if !found {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// editorHint is a hint when the IDE for subtask code is not chosen or not found.
func editorHint(cfg config.Config) string {
	if cfg.Editor != "" {
		if err := editor.Available(cfg.Editors[cfg.Editor]); err != nil {
			return i18n.T("IDE %s (editor in the config) not found: %v", cfg.Editor, err)
		}
		return ""
	}
	var found []string
	for _, name := range slices.Sorted(maps.Keys(config.EditorPresets)) {
		if editor.Available(config.EditorPresets[name]) == nil {
			found = append(found, name)
		}
	}
	if len(found) > 0 {
		return i18n.T("no IDE chosen for the board and tq open to open subtask code: set editor in the config; installed: %s", strings.Join(found, ", "))
	}
	return i18n.T("no IDE chosen for the board and tq open to open subtask code: set editor in the config")
}

// installMod puts the mod into Herdr app, leaving a symlink alone: that is how a development copy is linked.
// linked means dest is a symlink to the sources; note is about the hotkey.
func installMod() (dest string, linked bool, note string, err error) {
	appHome := os.Getenv("HERDR_APP_HOME")
	if appHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false, "", err
		}
		appHome = filepath.Join(home, ".config", "herdr-app")
	}
	if _, err := os.Stat(appHome); err != nil {
		return "", false, "", i18n.Errorf("Herdr app not found (%s) — install it and run setup again", appHome)
	}
	dest = filepath.Join(appHome, "mods", "tq-board")
	if fi, err := os.Lstat(dest); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return dest, true, "", nil
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", false, "", err
	}
	err = fs.WalkDir(herdrapp.Mod, "tq-board", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := herdrapp.Mod.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, filepath.Base(p)), b, 0o644)
	})
	if err != nil {
		return dest, false, "", err
	}
	return dest, false, bindBoardKey(appHome), nil
}

const (
	boardKey     = "cmd-shift-b"
	boardCommand = "mod.open:tq-board" // Herdr app command that opens the board over the window
)

// bindBoardKey binds opening the board over any space to cmd-shift-b if the key is free.
func bindBoardKey(appHome string) string {
	path := filepath.Join(appHome, "keys.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return i18n.T("hotkey not bound: no keys.json")
	}
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		return i18n.T("hotkey not bound: keys.json could not be parsed")
	}
	global, _ := keys["global"].(map[string]any)
	if global == nil {
		global = map[string]any{}
		keys["global"] = global
	}
	if cur, taken := global[boardKey]; taken {
		if cur == boardCommand {
			return ""
		}
		return i18n.T("%s is already taken (%v) — bind the board to a key of your own in keys.json: %q", boardKey, cur, boardCommand)
	}
	global[boardKey] = boardCommand
	out, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return ""
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		return i18n.T("hotkey not bound: %v", err)
	}
	return ""
}

// installSkills puts skills into ~/.agents/skills and links them from ~/.claude/skills.
// A symlink instead of a directory is a development copy and is left alone.
func installSkills() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(skills.FS, ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		dest := filepath.Join(home, ".agents", "skills", name)
		if fi, err := os.Lstat(dest); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			names = append(names, i18n.T("%s (symlink, leaving it alone)", name))
			continue
		}
		err := fs.WalkDir(skills.FS, name, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := skills.FS.ReadFile(p)
			if err != nil {
				return err
			}
			out := filepath.Join(dest, strings.TrimPrefix(p, name+"/"))
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return err
			}
			return os.WriteFile(out, b, 0o644)
		})
		if err != nil {
			return names, err
		}
		link := filepath.Join(home, ".claude", "skills", name)
		if _, err := os.Lstat(link); os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				return names, err
			}
			if err := os.Symlink(filepath.Join("..", "..", ".agents", "skills", name), link); err != nil {
				return names, err
			}
		}
		names = append(names, name)
	}
	removeOldSkills(home)
	return names, nil
}

// removeOldSkills drops the copies of skills tq used to ship separately; symlinks are someone's dev copy.
func removeOldSkills(home string) {
	for _, name := range config.OldSkills() {
		dir := filepath.Join(home, ".agents", "skills", name)
		if fi, err := os.Lstat(dir); err != nil || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		os.RemoveAll(dir)
		link := filepath.Join(home, ".claude", "skills", name)
		if target, err := os.Readlink(link); err == nil && target == filepath.Join("..", "..", ".agents", "skills", name) {
			os.Remove(link)
		}
	}
}

// agentHints are agent commands from the config that are not in PATH.
func agentHints(cfg config.Config) []string {
	seen := map[string]bool{}
	var out []string
	for pname := range cfg.Profiles {
		for _, r := range cfg.Routes {
			for _, st := range r {
				argv := cfg.AgentFor(pname, st)
				key := strings.Join(argv, " ")
				if len(argv) == 0 || seen[key] {
					continue
				}
				seen[key] = true
				if _, err := exec.LookPath(argv[0]); err == nil {
					continue
				}
				out = append(out, i18n.T("agent %s: command %s is not in PATH", key, argv[0]))
			}
		}
	}
	slices.Sort(out)
	return out
}

// recordBinPath tells the board where this tq lives: Herdr app has no PATH of the shell, and go install,
// brew and hand builds put tq in different places.
func recordBinPath() (string, error) {
	bin, err := os.Executable()
	if err != nil {
		return "", err
	}
	if bin, err = filepath.EvalSymlinks(bin); err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(home, ".config", "tq", "bin")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return bin, os.WriteFile(path, []byte(bin+"\n"), 0o644)
}
