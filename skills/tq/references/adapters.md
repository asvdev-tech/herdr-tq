# Adapters: where the watcher gets its facts

tq works without adapters: board, agents, stages. Without them the watcher only tracks agents, and the
person moves subtasks past the PR stages by hand. An adapter is a source of facts about PRs, CI, releases
and images, plus the task tracker and failed-build digests. With adapters the watcher moves subtasks and
wakes agents by itself, without spending tokens.

## Connecting

The `[adapters]` section of the config. A value is a built-in adapter name, a built-in with settings, or
an external command:

```toml
[adapters]
prs      = {name = "gitlab", host = "gitlab.example.com"}  # built-in with settings
releases = ["tq-mydeploy", "releases", "--env", "prod"]     # external: any program
```

No key — no source. `tq setup` never adds keys to this section. Facts move a subtask only on a watcher
stage: `handler = "watch"` with an `until` (`prs_merged`, `release_started`, `image_published`,
`chart_updated`, `artifact_published`, or `signal` with a `signal` name).

Kinds: `prs`, `releases`, `images`, `notices`, `signals` (watcher facts), `tracker` (task tracker), `ci_log`
(failed-build digest for agents).

## Built-in adapters

| Kind | Name | Needs |
|---|---|---|
| prs | `gitlab` | `glab` logged in to that GitLab (`glab auth login`); `host`, default gitlab.com |
| prs | `github` | `gh` logged in (`gh auth login`); `host`, default github.com |
| releases | `github-deployments` | `gh`; `environment` of Deployments, default production |

`gitlab` and `github` find a subtask's MRs/PRs by link (`tq link pr`) and by the subtask branch in the
repository of its clone, when origin is on that server. They report state, CI and failed jobs,
unresolved threads, conflicts, the reviewers' verdict, whether the PR can be merged and the landed
commit. `github-deployments` counts a deployment to the environment (Actions with `environment:`) as the
release when its commit contains the landed commit of the PR or the commit pushed by a `push` stage; if
only failed deployments contain it, the release failed.

tq stores no tokens: built-ins rely on their CLI's login, external adapters handle auth themselves.

## External adapter

tq runs the command once per task per pass: the task as JSON on stdin, a JSON array of facts of the
configured kind on stdout. Exit codes:

- `0` — the answer on stdout;
- `3` — partial answer: facts on stdout are valid, stderr says what failed (one of several sources
  errored). tq applies the facts and shows the error;
- `4` — login needed: tq does not call this adapter for the other tasks of the pass;
- anything else — error; stderr goes to the watcher log and to the board.

Task on stdin:

```json
{
  "key": "PROJ-1",
  "tickets": ["PROJ-1"],
  "subs": [
    {"suffix": "api", "until": "release_started", "release": "release_started", "phase": "waiting",
     "branch": "PROJ-1-api", "clone": "/Users/me/src/svc",
     "prs": [{"repo": "team/svc", "number": 12, "url": "https://…", "state": "merged", "head": "…",
              "merge_commit": "…"}],
     "commits": [{"repo": "git@gitlab.com:team/svc.git", "sha": "…", "branch": "main"}]}
  ],
  "known": {"team/svc#12": "merged"}
}
```

- `tickets` — ticket keys of the task;
- `signal` — at a stage with `until = "signal"`, the name of the event it waits for (absent otherwise);
- `release` — the `until` of the route's release stage: tells the adapter how the subtask is released;
- `branch`, `clone` — subtask branch and local clone: find PRs without a link;
- `merge_commit` — the commit the PR landed with (merge, squash, or the PR head on fast-forward), if a
  `prs` adapter reported it;
- `commits` — what a `push = true` stage pushed to the default branch without a PR (`repo` — origin URL).

`prs` answer:

```json
[{"sub": "api", "repo": "team/svc", "number": 12, "url": "https://…", "state": "open",
  "head": "abc1234…", "ci": "failed", "open_threads": 2, "merge_commit": "",
  "failed_builds": [{"name": "test", "url": "https://…"}],
  "conflict": false, "review": "changes", "can_merge": false,
  "auto_review_done": true, "auto_review_commit": "abc1234", "auto_review_findings": 1}]
```

`state`: open | merged | declined. `ci`: ok | failed | running | none. `sub` may be empty if the PR is
not tied to a subtask. Optional:

- `conflict` — the PR conflicts with its target branch;
- `review` — people's verdict on the current head: `approved`, `changes`, or empty when there is none;
- `can_merge` — the hosting would merge the PR now by its own rules: required approvals, checks,
  blocking comments, conflicts. Leave it out when unknown;
- `auto_review_*` — an automated reviewer (a bot) has looked at `auto_review_commit` and left
  `auto_review_findings` comments.

A conflict or `changes` calls the person. "Ready to merge" follows `can_merge` when the adapter reports
it; without it, an approval or a clean automated review with a green build and no conflict.

`releases` answer — per subtask whose code has landed (PR or push):

```json
[{"sub": "api", "started": true, "deployed": true, "version": "v42", "deployed_at": "2026-12-16T12:03:10Z"}]
```

A rollout that failed or was rolled back: `{"sub": "api", "failed": true, "version": "v42", "failure":
"rolled back: health check", "url": "https://…"}` — the person is called right away, without waiting for
the release timeout, or at a stage with `wake` the agent that wrote the code. `url` (optional) — the failed build or
rollout: tq passes it on and asks `ci_log` for its digest.

`images` answer:

```json
[{"sub": "api", "images": ["team/base:1.2"], "missing": []}]
```

`notices` answer — anything the person should see that tq does not model itself: alerts, checks after
a rollout, a security scan. The adapter decides the tone, which is the color on the board: `broken`
(something broke), `answer` (a decision is needed), `ok` (all is well, the person decides what next).

```json
[{"sub": "api", "key": "alert-5xx-2026-12-18T10:00", "tone": "broken", "text": "5xx rate above 1% since the rollout"}]
```

Report all current notices every pass: one no longer reported is closed. A `key` is shown once: closed
by the person or no longer reported, it does not come back, so put the occurrence (time, version) into
it. On exit code `3` nothing is closed, as the list may be incomplete.

`signals` answer — events from any system for stages with `until = "signal"`: an approval, a signature,
an answer from another team. tq asks only about tasks with a subtask waiting for a signal (`signal` in
the task) and acts on a fact only when its `name` is what the subtask's stage waits for now:

```json
[{"sub": "contract", "name": "legal_approved", "done": true, "text": "approved by legal", "url": "https://…"}]
```

`done` — the event happened, the subtask moves on. `failed` with `text` — it went wrong: the person is
called, or at a stage with `wake` the agent of that session; a new `text` is a new failure. Exactly one of
`done` and `failed`. Without an adapter, a script or a person reports the same with
`tq signal <task>/<sub> <name> [--fail] [--text "…"] [--url …]`.

Two kinds are request/response objects rather than watcher facts:

- `tracker` — any task tracker (Jira, Linear, YouTrack, GitHub or GitLab issues). Ticket keys tq accepts:
  `PROJ-123`, `#123`, `repo#123`; `ticket_url` in the profile is the link template.
  `{"op": "issue", "key": "PROJ-1"}` → `{"summary": "…", "description": "…"}`;
  `{"op": "status", "key": …}` → `{"status": "In Progress"}`;
  `{"op": "transition", "key": …, "transition": "Done", "resolution": "Fixed"}` → `{"moved": true}`
  (`false` — the ticket is already in that status).
- `ci_log`: `{"url": "<build URL>"}` → `{"digest": "…"}` — failed step and log lines before the error.

tq validates every answer against the contract: a fact for an unknown subtask, a state, CI, review or
tone outside the lists, `deployed` without `started` or together with `failed`, a signal without `name`
or not exactly one of `done` and `failed` — and the answer is rejected with an error.

## Writing one

1. Pick the kinds your system can answer. Releases are the usual gap: "is this commit deployed".
2. Write a program in any language: read stdin, call your system, print JSON. A Go starting point is
   `examples/adapter` in the tq repository; the minimal shape is:

   ```sh
   #!/bin/sh
   # releases: everything merged is deployed as v1 (replace with a call to your system)
   jq '[.subs[] | select(any(.prs[]?; .state == "merged") or ((.commits // []) | length > 0))
        | {sub: .suffix, started: true, deployed: true, version: "v1"}]'
   ```

3. Settings (environment, region, endpoints) go into the command line in the config, or into the
   adapter's own config file; secrets — into its own login or environment, never into the tq config.
4. Put it on PATH, add it to `[adapters]`, check: `tq adapter check releases` (sample task) or
   `tq adapter check releases <task>` (a real one).
5. For release facts to matter, the route needs a watcher stage: `{stage = "Release", handler = "watch",
   until = "release_started"}`.

An adapter package is an adapter shipped with its skill addons and an example config for one
infrastructure (routes, adapters, skill addons): `tq setup --from <example>` creates the config from it,
and later `tq setup` adds new settings from the same example (the `example` key in the config). For an
existing config the person asks the agent to add the package (`references/setup.md`).
