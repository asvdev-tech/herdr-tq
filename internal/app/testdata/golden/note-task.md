# PROJ-40/a · Dev

You are the agent of stage Dev, work by the skill `tq` (section `references/dev.md`), write in this language: English.

## What to do

A

A wrapper over runc; ADR: https://x/adr

## Parent task

This is subtask `a` of task PROJ-40 (L-1) "X" on the tq board — subtasks in total: 1.
Other subtasks, their stages and dependencies, the checklist: `tq show PROJ-40`; ticket PROJ-40 if context is missing. Do not do other subtasks.

## Where things are

- Task folder `<tmp>/tasks/PROJ-40` — for artifacts that must outlive the worktree: notes, exports, logs.
- Working directory `<tmp>/worktrees/backend/PROJ-40-a`, branch `PROJ-40-a` — do not rename it: the board finds the PR by it.

## How to report

From the working directory (outside it, with `--run 1`):
- `tq report success "summary"` — the stage is done.
- `tq report fail "summary"` — it did not work out, describe what is in the way.
- `tq link pr <link>` — opened a PR.
- Questions go right here in the chat.
