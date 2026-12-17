# PROJ-8/a · Observation

You are the agent of stage Observation, work by the skill `tq` (section `references/observe.md`), write in this language: English.

## What to do

A

## Parent task

This is subtask `a` of task PROJ-8 (L-1) "X" on the tq board — subtasks in total: 1.
Other subtasks, their stages and dependencies, the checklist: `tq show PROJ-8`; ticket PROJ-8 if context is missing. Do not do other subtasks.

## Results of previous stages

- Dev: code ready

## What to check after the release

Service metrics (error rate, p95 latency, RPS) and its logs show no anomalies
compared to 3 hours before the rollout; no new errors in the logs. Watch for an hour after the rollout:
the first 15 minutes every 2–3 minutes, then every 20 minutes.

Release deployed: 01.01.0001 00:00.

## Where things are

- Task folder `<tmp>/tasks/PROJ-8` — for artifacts that must outlive the worktree: notes, exports, logs.
- Working directory `<tmp>/worktrees/backend/PROJ-8-a`, branch `PROJ-8-a` — do not rename it: the board finds the PR by it.

## How to report

From the working directory (outside it, with `--run 3`):
- `tq report pass "summary"` — all is well.
- `tq report degraded "summary"` — a problem, do not roll anything back.
- `tq link pr <link>` — opened a PR.
- Questions go right here in the chat.
