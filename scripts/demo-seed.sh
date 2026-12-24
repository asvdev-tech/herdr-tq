#!/bin/sh
# Demo registry for board development: made-up tasks in every state.
# Requests, PRs and "forgotten" come only from the watcher, so they are written to SQLite directly.
set -eu

export TQ_HOME="${TQ_HOME:-$HOME/.local/share/tq-demo}"
export TQ_CONFIG="${TQ_CONFIG:-$TQ_HOME/config.toml}"
rm -rf "$TQ_HOME"
tq() { command tq "$@" >/dev/null; }
tq init
# Keys are made up: the demo has no tracker.
sed -i '' -E '/^(ticket_on_|ticket_resolution)/d' "$TQ_CONFIG"
# Work without code: a draft in the task folder, an approval from outside, a summary right after it.
cat > "$TQ_HOME/approval.toml" <<'TOML'
approval = [
  {stage = "Todo",     handler = "human"},
  {stage = "Draft",    handler = "agent", skill = "tq/research", workdir = "task"},
  {stage = "Approval", handler = "watch", until = "signal", signal = "legal_approved", wake = "Draft"},
  {stage = "Summary",  handler = "agent", skill = "tq/research", workdir = "task"},
  {stage = "Done",     handler = "terminal"},
]
TOML
sed -i '' "/^\[routes\]$/r $TQ_HOME/approval.toml" "$TQ_CONFIG"
# Code routes need a local clone; tq checks only that it is a git repository.
for r in backend frontend worker scripts; do mkdir -p "$TQ_HOME/clones/$r/.git"; done
c="$TQ_HOME/clones"

tq new "Support X in backend and frontend" --ticket PROJ-500
tq sub add PROJ-500 api "backend: API for X" --repo "$c/backend"
tq sub add PROJ-500 client "frontend: X client" --after api:Observation --skip Research --repo "$c/frontend"
tq sub add PROJ-500 flag "frontend: feature flag" --after client --skip Research --repo "$c/frontend"
tq check add PROJ-500 "Agree with security"
tq check add PROJ-500 "Update the docs"
tq move PROJ-500/api Dev
tq move PROJ-500/api Observation
tq move PROJ-500/client Dev
tq move PROJ-500/client Review --reason "demo: PR added below"
tq check done PROJ-500 1
tq sub add PROJ-500 metrics "backend: metrics for X" --skip Research --repo "$c/backend"
tq move PROJ-500/metrics Release

tq new "Migrate logs to the new format" --ticket PROJ-470
tq sub add PROJ-470 schema "Event schema" --skip Research --repo "$c/worker"
tq sub add PROJ-470 writer "Event writer in worker" --after schema --skip Research --repo "$c/worker"
tq sub add PROJ-470 dash "Dashboard" --route quick --repo "$c/frontend"
tq move PROJ-470/schema Dev
tq move PROJ-470/schema Review --reason "demo: PR added below"
tq move PROJ-470/writer Dev --reason "demo: the review round limit below"

tq new "Sort out noisy alerts" --ticket PROJ-512
tq sub add PROJ-512 threshold "Error rate threshold" --route quick --repo "$c/backend"
tq sub add PROJ-512 dedup "Remove a duplicate alert" --route quick --repo "$c/backend"
tq move PROJ-512/threshold Done
tq move PROJ-512/dedup Done

tq new "Investigate a cache for search" --ticket PROJ-530
tq sub add PROJ-530 misses "Measure cache misses" --repo "$c/backend"
tq move PROJ-530/misses Research

tq new "Update dependencies in backend" --ticket PROJ-541
tq sub add PROJ-541 deps "Update Go modules" --route quick --repo "$c/backend"
tq move PROJ-541/deps Dev
tq pause PROJ-541 --until 7d --reason "waiting for a library release"

tq new "Personal backup script" --profile personal
tq sub add L-6 script "Script and launchd" --route quick --repo "$c/scripts"

tq new "Contract with a data vendor" --ticket PROJ-570
tq sub add PROJ-570 terms "Draft the terms" --route approval
tq sub add PROJ-570 dpa "Data processing agreement" --route approval
tq move PROJ-570/terms Approval
tq move PROJ-570/dpa Draft

tq new "Review a neighbour team's design doc" --ticket PROJ-555
tq new "Set up queue alerts" --ticket PROJ-560

tq new "Remove an old endpoint" --ticket PROJ-421
tq sub add PROJ-421 handler "Remove the handler" --route quick --repo "$c/backend"
tq move PROJ-421/handler Done
tq close PROJ-421

db="$TQ_HOME/tq.db"
now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
old=$(date -u -v-9d +%Y-%m-%dT%H:%M:%SZ)
sqlite3 "$db" <<SQL
INSERT INTO requests (task_id, sub_id, kind, text, created_at)
  SELECT t.id, s.id, 'changes_requested', 'Reviewers asked for changes: frontend #17', '$now'
  FROM tasks t JOIN subtasks s ON s.task_id = t.id WHERE t.ticket = 'PROJ-500' AND s.suffix = 'client';
INSERT INTO requests (task_id, sub_id, kind, text, created_at)
  SELECT t.id, s.id, 'conflict', 'PR conflicts with the target branch: worker #9', '$now'
  FROM tasks t JOIN subtasks s ON s.task_id = t.id WHERE t.ticket = 'PROJ-470' AND s.suffix = 'schema';
INSERT INTO requests (task_id, sub_id, kind, text, created_at)
  SELECT t.id, s.id, 'result', 'Look at the result: misses are 4%, a cache will not pay off', '$now'
  FROM tasks t JOIN subtasks s ON s.task_id = t.id WHERE t.ticket = 'PROJ-530' AND s.suffix = 'misses';
INSERT INTO prs (task_id, sub_id, repo, number, url, state, head, ci, open_threads, source, seen_at)
  SELECT t.id, s.id, 'frontend', 17, 'https://example.invalid/pr/17', 'open', 'abc123', 'ok', 2, 'branch', '$now'
  FROM tasks t JOIN subtasks s ON s.task_id = t.id WHERE t.ticket = 'PROJ-500' AND s.suffix = 'client';
INSERT INTO prs (task_id, sub_id, repo, number, url, state, head, ci, open_threads, source, seen_at)
  SELECT t.id, s.id, 'worker', 9, 'https://example.invalid/pr/9', 'open', 'def456', 'running', 0, 'branch', '$now'
  FROM tasks t JOIN subtasks s ON s.task_id = t.id WHERE t.ticket = 'PROJ-470' AND s.suffix = 'schema';
INSERT INTO requests (task_id, sub_id, kind, text, created_at)
  SELECT t.id, s.id, 'rounds', '3 rounds of "Self-review", comments remain: retries are not bounded — answer here what to do: the Dev agent gets it', '$now'
  FROM tasks t JOIN subtasks s ON s.task_id = t.id WHERE t.ticket = 'PROJ-470' AND s.suffix = 'writer';
UPDATE tasks SET last_activity = '$old' WHERE ticket = 'PROJ-470';
SQL
date -u +%Y-%m-%dT%H:%M:%SZ > "$TQ_HOME/changed"
echo "demo registry: $TQ_HOME"
