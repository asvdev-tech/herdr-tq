# Working on herdr-tq

tq is a Go CLI plus a board mod for Herdr app. Read `README.md` for what it does.

## Build and check

```sh
go build ./... && go vet ./... && go test ./...
go build -o ~/.local/bin/tq ./cmd/tq     # try it locally; `tq setup` installs the mod and the skill
```

Goldens (`testdata/golden`, `testdata/*.golden`) are rewritten with `go test ./<pkg> -update`. After that,
read the diff: only the text you meant to change may differ.

The board mod (`herdr-app/tq-board/main.js`) has no build step: `node --check` it.

## Layout

| Path | What |
|---|---|
| `cmd/tq` | entry point; repo-wide guard tests |
| `internal/model` | domain: routes, stages, statuses, rules; no I/O |
| `internal/store` | SQLite; `schema.sql`, then append-only `migration2.sql`, `migration3.sql`…; never edit a released one |
| `internal/app` | use cases: tasks, subtasks, agents, facts, edit; talks to the outside only through `Runtime` |
| `internal/agents` | Herdr app tabs (`Executor`) and git (`Git`): the implementations behind `Runtime` |
| `internal/facts`, `internal/sources` | adapter contract and adapters (built-in and external command) |
| `internal/watch` | the watcher pass |
| `internal/cli` | commands, setup, the watcher's schedule (launchd, systemd); the only place that wires everything together |
| `internal/i18n` | translations; English is the source |
| `internal/selfupdate` | latest release from GitHub, replacing the binary (`tq selfupdate`) |
| `herdr-app/tq-board` | the board mod |
| `skills/tq` | the agent skill: `SKILL.md` routes to `references/*.md` |

Dependencies point inward: `model` ← `store` ← `app` ← `cli`. `app` does not call git or Herdr directly —
add a method to the interface in `Runtime` instead, so tests can fake it.

## Rules that tests enforce

- **English only.** Code, comments, tests, docs, skills. Other languages live only in catalogs.
- **Every message a person or an agent sees** goes through `i18n.T("literal", args...)` / `i18n.Errorf`
  with a string literal, and its Russian translation goes into `internal/i18n/ru_*.go`. The catalog
  completeness test fails otherwise. Tests run in English.
- **No company specifics.** No company names, internal hosts or ticket keys of a real organisation; use
  `example.com`. Anything tied to one company belongs to its own adapter and example config.

## Comments

A comment earns its place only when it says what the code can't: why a non-obvious choice was made, which
outside constraint forces it, what breaks if someone makes the "obvious" edit.

- At most two lines per comment block; a script header at most ten.
- Don't retell the code: if a line reads clearly from its names and signature, it gets no comment.
- Don't repeat what `README.md`, `skills/tq/references/` or a commit message already says — a half-line
  pointer at most.
- Don't comment defaults or constants whose name says it all.
- Don't write what goes stale with the next edit of a nearby line.
- Applies to every file in a change — Go, JS, TOML, SQL, shell. Read your own diff once for comments
  before committing.

If an explanation does not fit in two lines, it belongs in the docs or the commit message; the code keeps a
one-line gist.

## Conventions

- Stages, routes, checks are config (`internal/config/example.toml`), not code.
- The adapter contract is a public API, and `skills/tq/references/adapters.md` is its only description.
  Any change to what tq and an adapter exchange — kinds, JSON fields and their values, `until` values,
  exit codes, the tracker and `ci_log` requests — goes into that file in the same change, and only
  compatibly: old adapters must keep working.
- The skill and the board mod are embedded into the binary: edit `skills/tq/…` and `herdr-app/…`, never
  the installed copies.
- Demo data for the board: `sh scripts/demo-seed.sh`, then "tq: demo board" in Herdr app; README
  screenshots are taken from it with `herdr-app shot`.
