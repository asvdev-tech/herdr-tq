# Setting up tq

tq is a CLI and a board. The model and rules live in `tq`; the config is `~/.config/tq/config.toml`;
the board in Herdr app only displays. Details: `tq help`, comments in the config, `tq init --example`
(the built-in example with comments).

Talk to the person in their language. Ask one block at a time, propose a default, edit the config only
after "ok". After every edit run `tq list` — it loads the config and shows an error right away (unknown
keys are errors too).

## 1. Install

1. `tq help` works? If not, the person installs it:
   `curl -fsSL https://raw.githubusercontent.com/asvdev-tech/herdr-tq/main/install.sh | sh` — it puts `tq` into
   `~/.local/bin` and runs `tq setup`. With Go: `go install go.asvdev.tech/herdr-tq/cmd/tq@latest` (the binary
   lands in `$(go env GOPATH)/bin`, which must be on PATH).
2. An adapter package (an adapter, its skill addons and an example config for their infrastructure, see
   `references/adapters.md`) and no config yet? `tq setup --from <example>`, otherwise `tq setup`. Show the
   output. It is idempotent: rerun after any fix. The config already exists — see "Adding an adapter package".
3. Fix the lines marked ✗:
   - **adapter …** — the external adapter command from `[adapters]` is not on PATH: install it.
   - **Herdr app not found** — the person installs Herdr app and reruns setup.
   - **watcher** — show the launchctl error; `tq watch status` shows whether it is on.
   - lines with `!` are warnings: agents' commands missing, IDE not chosen, skills from the config not
     installed, no adapters — go through them in step 2.
4. Tell where the board is: Herdr app command palette → "tq: task board" (or cmd-shift-b).

## 2. Tune the config

Read the whole config first.

- **Language** — `agent_language`: the language agents write answers, PR descriptions and reports in.
- **Agents** (`[agents]`, `[profiles.*] agent`): the command that starts an agent — `claude`, `codex`,
  or a wrapper. Profiles split work and personal tasks: own agent, default check, ticket transitions,
  `remote_control` (sessions visible in the Claude phone app).
- **Routes** (`[routes]`) — how subtasks of each kind go. Show the routes and their comments. Stage fields:
  - `handler`: `human`, `agent` (+ `skill`: `tq/dev` is a section of the `tq` skill, a plain name is your
    own skill), `watch` (+ `until`), `terminal` (last);
  - `until` for watch stages: `prs_merged`, `release_started`, `image_published`, `chart_updated`,
    `artifact_published` — needs an adapter that reports it; `until = "signal"` with `signal = "<name>"`
    waits for an event of any system (an approval, a signature): a `signals` adapter or `tq signal`
    reports it, and the stage needs no repository. An agent stage right after a watch stage starts by itself
    once the watcher moves the subtask, as after another agent's report; a move by the person starts nothing;
  - `push = true` on an agent stage — the agent merges into the default branch itself, no PR; tq
    records the pushed commit for release lookup (`references/push.md`). For people who work without PRs;
  - `workdir = "task"` on an agent stage — the agent works in the task folder, without a repository: for
    work without code (a report, a draft, an analysis). By default an agent works in a worktree of the
    subtask's repository. A route with a worktree agent, a push or a watch stage works with code, and tq
    does not create its subtasks without `--repo`;
  - `continue = "Dev"` — the agent continues that stage's session; `on_changes = "Dev"` + `max_rounds` — where
    a "changes" outcome returns and how many rounds before the person is called (then the subtask waits there
    unstarted, and the person's answer to the request becomes that agent's task); `optional` — the stage can
    be skipped per subtask; `requires = "check"` — needs a post-release check; `start_after =
    "release_deployed"` — the agent starts after the rollout;
  - `wake = "Dev"` on a stage where something can break after the agent handed work over (PR review,
    release, observation): the watcher wakes that session on any failure it sees there — failed CI, review
    comments, requested changes, a conflict, a failed release; a woken agent calls the person itself if needed.
    Skills: `tq/ci` for builds and releases, `tq/pr` for the rest; `on_ci`, `on_comments` or
    `[profiles.*.skills]` swap them. Without `wake` only the person is called. With an adapter, propose
    `wake = "Dev"` on its watch stages.

  Ask whether there are subtasks without code worth tracking by stages (approvals, waiting for others,
  reports): add a route of human stages like `{stage = "Waiting", handler = "human", title = "Waiting for
  others"}`, agent stages with `workdir = "task"`, and `until = "signal"` stages where another system
  says when to go on. Do not add
  stages "just in case": empty columns only clutter.
- **Post-release checks** (`[checks]`): what the person looks at after a deploy — dashboards, metrics,
  logs, alerts, how long. One entry per kind of service: `title`, `text` (the observation agent's brief),
  `by` (`agent` or `me` — the watcher only calls the person). Pick `default_check`.
- **IDE** (`editor`): where the board and `tq open` open worktrees — `openidea`, `idea`, `goland`, `zed`,
  `code`, or one of their own in `[editors]`. `tq setup` lists installed ones.
- **Adapters** (`[adapters]`) — what lets the watcher move subtasks by itself. Ask where the code lives
  and how it is deployed, then read `references/adapters.md`:
  - GitLab → `prs = {name = "gitlab", host = "…"}`, needs `glab auth login` (the person runs it);
  - GitHub → `prs = "github"`; deploys via Actions environments → `releases = "github-deployments"`;
  - anything else (own deploy system, a tracker, another CI) → an external adapter: write it with the person
    following `references/adapters.md` → "Writing one", check with `tq adapter check <kind> [<task>]`;
  - routes need matching watch stages, otherwise facts have nothing to move.
- **Skill addons** (`[skill_addons]`, per profile `[profiles.*.skill_addons]`): own rules for agents.
  Never edit the `tq` skill — `tq setup` overwrites it. Write a regular skill and list it as an addon:
  `"tq/dev" = ["team-dev-rules"]`; any installed skill works, e.g. `"tq/open-pr" = ["deslop"]`. tq names the
  addons to the agent next to the skill; where they disagree, the addon wins. A different skill for a
  stage — `[profiles.*.skills]`. Rules of one repository — its `CLAUDE.md`.
- **Timing**: `stale_after` — silence after which a task is "forgotten"; `archive_after` — how long a closed task stays on the board; `[watch] every`, `prs_every`.
- **Pipeline**: `[pipeline] max_agents` — how many agents `tq pipeline` lets run on the whole board at once.

## Adding an adapter package

The config exists, and the person installs an adapter package (`tq setup --from` refuses an existing
config). After "ok":

1. Put `example = "<path to the example>"` at the top of the config and run `tq setup`: it adds what the
   config lacks — shared settings, routes and checks under new names, skill addons — and prints hints.
   Shared settings of a newer tq that the package's example does not mention come from tq's own example.
2. `[adapters]` and profile settings (ticket transitions and the like) are the person's own: `tq setup`
   never adds them. Propose them from the example as one diff; where the person already has a key, ask.

Then `tq list` and `tq setup` once more: it reports skill addons that are not installed.

Do not rename existing stages that subtasks are on (`tq list` shows them) — the subtasks lose their
stage. Add a new stage; rename the label with `title`.

## 3. Next

Offer to put the first tasks on the board — `references/plan.md` ("take my tasks from the sprint").
