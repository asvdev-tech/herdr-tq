# A task on the tq board

Write to the registry only through `tq` (`tq --help`). Read with `tq show <task> --json`, `tq list --json`; a task closed long ago is in `tq list --archived --json`.

- Bring from the tracker — `tq import KEY`.
- Break down: gather context (ticket, links, code), discuss the solution with me, propose subtasks — one
  per PR/service: suffix, title, route (by how it is rolled out; routes with explanations are in `[routes]` in `~/.config/tq/config.toml`), repository, dependencies. After "ok" —
  `tq sub add … --repo <clone> --note "…"`; a route that works with code does not take a subtask without
  `--repo`, so ask where the clone is. If the decision is already made, skip the route's research stage (`--skip <stage>`).
- Suffix — a short name of what the subtask changes: `api`, `client`, `migration`, `alerts`; not letters or
  numbers. It becomes part of the branch, worktree and workspace names, and of `--after` dependencies.
- `--note` — what was decided, 3–10 lines in plain words: what to do and how to tell it is done.
  Details go as a link to an ADR or thread, not a retelling. The subtask's agent does not see this session.
- Change an existing subtask — `tq sub update <task>/<suffix>` with flags `--note`, `--repo`,
  `--order N` (execution order, the number on the card), `--after` (adds a dependency), `--drop-after` (removes one), `--title` (`tq help`).
- Rewrite the whole breakdown — `tq edit <task> --print` → edit → `tq edit <task> --file -`: title,
  ticket, profile, checklist, subtasks and their routes in one transaction. For the task title alone, `tq rename` is simpler.
- The session starts in the task folder (`tq dir show <task>`): notes, exports, drafts go there, not into
  repositories or the home directory. Subtask agents see the same folder.
- Do not move stages or start agents unless asked. To run the whole task by itself — `references/pipeline.md`.
