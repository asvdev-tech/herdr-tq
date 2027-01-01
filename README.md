# herdr-tq

**A task board for Herdr app where coding agents do the stages and a watcher moves the rest.**

You split a task into subtasks — one per PR or service. Each subtask walks a route of stages:
research, dev, self-review, test, PR, review, release, observation. Agent stages run Claude Code or Codex in
their own Herdr app tab and worktree; watcher stages follow your git hosting and deploys and move the
subtask when the PR is merged or the release is out — no tokens spent on waiting. You step in where the
board says *needs me*.

![Subtasks by stage](docs/images/lanes.png)

## Why

- **Agents in parallel, without losing track.** Every subtask has its own worktree, tab and brief. The
  board shows which agent works, which waits for you, which is done.
- **A whole task on its own.** A pipeline starts subtasks as their dependencies allow, keeps the number of
  running agents within your limit, and asks the task agent to sum up at the end.
- **Stages are config, not code.** Routes are lists of stages in TOML: who handles each one (you, an agent
  with a skill, the watcher) and what it waits for.
- **The boring part is automatic.** The watcher sees merged PRs, failed CI and releases, review comments and
  conflicts, starts the next stage, hands failures to the agent that wrote the code, reminds you when a
  release is late.
- **Works with your stack.** Built-in adapters for GitLab and GitHub; anything else — your deploy system,
  tracker, CI — is a small program that prints JSON.

![Tasks](docs/images/tasks.png)

## Install

Requirements: macOS or Linux, Herdr app, git, and Claude Code or Codex.

```sh
curl -fsSL https://raw.githubusercontent.com/asvdev-tech/herdr-tq/main/install.sh | sh
```

The script downloads the latest release for your system, checks its checksum, puts `tq` into `~/.local/bin`
and runs `tq setup`. With Go 1.27+ you can build it instead:
`go install go.asvdev.tech/herdr-tq/cmd/tq@latest && tq setup`.

Update with `tq selfupdate`: it installs the latest release in place of the current binary and reruns
`tq setup`.

`tq setup` creates `~/.config/tq/config.toml`, installs the board mod into Herdr app and the agent
skills, and starts the watcher (a launchd agent on macOS, a systemd user timer on Linux). It is
idempotent: run it again after an upgrade.

Then ask your agent to **"set up tq"** — the `tq` skill walks through the config with you: routes,
post-release checks, IDE, and adapters for your git hosting and deploys. Open the board from the Herdr app
command palette — *tq: task board* (or ⌘⇧B).

## Board keys

| Action | macOS | Linux |
|---|---|---|
| Open the board over the window | ⌘⇧B | Super+Shift+B |
| Tasks view | ⌘1 | Super+1 |
| Subtasks view | ⌘2 | Super+2 |
| Search the board: subtasks on Subtasks, tasks and their subtask titles on Tasks | ⌘F | Super+F |
| Send a reply, a reason or a new title | Enter | Enter |
| Leave the search field, close the dialog, the edit, the panel; then clear the search, leave the archive and close the board | Esc | Esc |

`tq setup` binds ⌘⇧B only if the key is free in Herdr app's `keys.json`; otherwise it says so, and you
can bind `mod.open:tq-board` to a key of your own. ⌘1, ⌘2 and ⌘F work while the board has focus and leave
Herdr app's tab switching alone elsewhere.

## How it works

```mermaid
flowchart LR
  Todo([Todo<br/>you]) --> Dev[Dev<br/>agent] --> SR[Self-review<br/>agent] --> Test[Test<br/>agent]
  Test --> PR[Open PR<br/>agent] --> Review{{Review<br/>watcher: PR merged}}
  Review --> Release{{Release<br/>watcher: deployed}} --> Obs[Observation<br/>agent] --> Done([Done])
```

- A **task** is what you track (often a ticket in your tracker); **subtasks** are the units of delivery.
- A **route** is the list of stages a subtask goes through; each stage has a **handler**:
  `human`, `agent` (with a skill), `watch` (waits for a fact) or `terminal`.
- An **agent stage** gets a brief: the task, what was decided, results of earlier stages. The agent
  reports back with `tq report`, and the board moves the subtask on. When an agent or the watcher brings
  the subtask to the next agent stage, its agent starts by itself.
- A **watch stage** waits for a fact from an **adapter**: PR merged, release started, image published,
  or any event of your own (`until = "signal"`: an approval, a signature) from an adapter or `tq signal`.
- Everything you have to do shows up as **needs me**: a question from an agent, a result to accept, a
  failed check.
![A subtask](docs/images/card.png)

## Pipeline

A pipeline runs a whole task by itself: subtasks start as their dependencies (`--after`) allow, and you
step in only where the board says *needs me*.

- **Prepare.** *Prepare pipeline* on the task's panel (or `tq session PROJ-1 --pipeline`) asks the task
  agent to find what would stop the subtask agents — undecided forks, a missing repository, a repository
  Claude does not trust yet — and to bring it to you. After your "ok" it starts the run.
- **Start.** `tq pipeline PROJ-1` starts the subtasks that may go now and each next one once its
  dependencies are done; its agents do not wait for your "ok" on their plan unless something is disputable.
  `--check` only shows what would stop it.
- **Limits.** At most `[pipeline] max_agents` agents run on the whole board (3 by default), and `--max N`
  for the task. A subtask already on its way goes before a new one.
- **Finish.** When every subtask got to `--until` (by default the end of its route), the task session is
  told to sum up, or you are. A subtask added with `--final` (route `summary`) does it instead: it waits
  for all the others and gets their results.
- **Tidy up and stop.** With `--close` a Done subtask gets its tabs closed and worktrees removed, unless
  something is unsaved there. `tq pipeline PROJ-1 --stop` starts no more agents; the running ones finish.

## Adapters

Without adapters tq still works — you move subtasks past the PR yourself. With them the watcher does it.

| Facts | Built-in | Needs |
|---|---|---|
| PRs, CI, review threads | `gitlab`, `github` | `glab` / `gh` logged in |
| Releases | `github-deployments` | `gh` |
| Events for `until = "signal"` | — | your program, or `tq signal` from a script |
| Anything else | your program | prints JSON to stdout |

```toml
[adapters]
prs      = {name = "gitlab", host = "gitlab.example.com"}
releases = ["my-deploy-adapter", "releases"]
```

Contract, exit codes and a sample: [skills/tq/references/adapters.md](skills/tq/references/adapters.md).
Check an adapter with `tq adapter check releases`. A company can ship an **adapter package** — the adapter, its
skill addons and an example config: `tq setup --from <example.toml>`, or ask your agent to add it to the config
you have.

No PRs in your workflow? The `direct` route has a **Push** stage: the agent merges into the default branch
itself, and tq records the commit to find the release.

## Config

`~/.config/tq/config.toml` — routes, agents, post-release checks, profiles (work / personal), IDE,
adapters. The annotated example: `tq init --example`.

- **Your rules for agents** — write a regular skill and list it as an addon:
  `[skill_addons] "tq/dev" = ["team-dev-rules"]`. Don't edit the `tq` skill: `tq setup` overwrites it.
- **Archive** — a task closed and quiet for `archive_after` (14 days by default, `"0s"` — never) leaves the
  board; *Archive* in the board header lists those tasks, and *Reopen* brings one back.
- **Language** — `language = "ru"` for tq's own messages and the board (English by default);
  `agent_language` for what agents write.

## Commands

```sh
tq new "Title" --ticket PROJ-1      # or: tq import PROJ-1
tq sub add PROJ-1 api "API for X" --repo ~/src/svc
tq run PROJ-1/api                   # start the agent of the current stage
tq pipeline PROJ-1 --until Review   # start subtasks as their dependencies allow
tq list                             # what is in progress and what is left
tq list --archived                  # closed tasks that left the board
tq edit PROJ-1                      # the whole task as TOML, applied in one transaction
tq watch                            # one watcher pass now
```

Full list: `tq help`. Agents use `tq report`, `tq ask` and `tq link pr` from their worktree.

## Development

```sh
go test ./...
sh scripts/demo-seed.sh   # demo registry in ~/.local/share/tq-demo; open "tq: demo board" in Herdr app
```

Data: `~/.local/share/tq/tq.db` (`TQ_HOME`), config: `TQ_CONFIG`. The board mod lives in `herdr-app/`,
skills in `skills/`; both are embedded into the binary.

## License

[Apache License 2.0](LICENSE). Copyright 2026 asvdev-tech.
