---
name: tq
description: >-
  Everything about tq, the task board for Herdr app: install and configure it (routes, agents, adapters to
  GitLab/GitHub/your deploys, writing an adapter), plan a task into subtasks and bring tasks from the tracker,
  prepare and start a pipeline over a task, and work on a stage when tq launches you as an agent (dev, review,
  test, PR, push, CI, review comments, research, post-release observation, summing up). Triggers: "set up tq",
  "tq setup", "connect tq to our deploys", "write a tq adapter", "put KEY on the board", "break down the task",
  "run the pipeline", "what am I working on", a brief from tq that mentions "tq report"; in Russian:
  «настрой tq», «заведи KEY на доску», «разложи задачу», «запусти пайплайн», «что у меня в работе».
---

# tq

tq is a CLI and a board: tasks split into subtasks, subtasks go through a route of stages handled by a
person, agents or the watcher. Read the section for what you are doing:

| You are | Read |
|---|---|
| installing or configuring tq | `references/setup.md`; adapters — `references/adapters.md` |
| planning a task with the person, bringing tasks from the tracker | `references/plan.md` |
| checking a task before a pipeline run and starting it | `references/pipeline.md` |
| an agent on a stage — the brief from tq names the section | `references/<section>.md`: `dev`, `review`, `test`, `open-pr`, `push`, `ci`, `pr`, `research`, `observe`, `summary` |

If the brief also names addon skills, load them too; where they disagree with this skill, the addon wins.

## Contract for an agent on a stage

The stage brief is in the first message. Run commands from your worktree; in the task folder (a stage with
`workdir = "task"`) add `--run N` from the brief.

- `tq report success "outcome"` — the stage is done and the subtask moves on; `tq report fail "what blocks it"`.
- `tq link pr <url>` — right after you open a PR.
- Ask questions directly in the chat. A background agent uses `tq ask "question"`.
- A brief for a new stage arrives in the same session — continue with it.
- The person gave you a task in the chat between stages (say, after the review round limit): do it and report
  as usual with `tq report` from your worktree — tq takes it as this session's run.
- Need another repository — `tq worktree add <path to clone>`: tq creates a worktree on the subtask branch and
  prints the path. Do not set up your own worktree or clone — tq won't see it or clean it up. Ask where the clone is.
- Artifacts that must outlive the worktree (notes, exports, logs) go to the task folder from the brief, not the repository.
- Asked to show code — `tq open path[:line]` opens the file in the person's IDE.

Outward actions (push, PR, comments, deploys) — only what was agreed. Do not merge PRs, do not move stages,
and do not rename the branch.
