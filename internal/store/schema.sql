CREATE TABLE tasks (
  id               INTEGER PRIMARY KEY,
  local_key        TEXT NOT NULL UNIQUE,
  ticket           TEXT UNIQUE,
  ticket_status    TEXT NOT NULL DEFAULT '',
  title            TEXT NOT NULL,
  profile          TEXT NOT NULL,
  dir              TEXT NOT NULL DEFAULT '',
  status           TEXT NOT NULL DEFAULT 'backlog',
  paused_until     TEXT,
  pause_reason     TEXT NOT NULL DEFAULT '',
  session_terminal TEXT NOT NULL DEFAULT '',
  session_space    TEXT NOT NULL DEFAULT '',
  rank             REAL NOT NULL,
  last_activity    TEXT NOT NULL,
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);

CREATE TABLE subtasks (
  id               INTEGER PRIMARY KEY,
  task_id          INTEGER NOT NULL REFERENCES tasks,
  suffix           TEXT NOT NULL,
  title            TEXT NOT NULL,
  note             TEXT NOT NULL DEFAULT '',
  route            TEXT NOT NULL,
  stage            TEXT NOT NULL,
  phase            TEXT NOT NULL,
  stage_entered_at TEXT NOT NULL,
  status           TEXT NOT NULL DEFAULT 'active',
  skipped          TEXT NOT NULL DEFAULT '[]',
  repo             TEXT NOT NULL DEFAULT '',
  branch           TEXT NOT NULL DEFAULT '',
  worktree         TEXT NOT NULL DEFAULT '',
  space            TEXT NOT NULL DEFAULT '',
  check_text       TEXT NOT NULL DEFAULT '',
  check_template   TEXT NOT NULL DEFAULT '',
  deployed_at      TEXT,
  rank             REAL NOT NULL,
  UNIQUE (task_id, suffix)
);

CREATE TABLE sub_worktrees (
  sub_id INTEGER NOT NULL REFERENCES subtasks,
  repo   TEXT NOT NULL,
  path   TEXT NOT NULL,
  PRIMARY KEY (sub_id, path)
);

CREATE TABLE checklist (
  id          INTEGER PRIMARY KEY,
  task_id     INTEGER NOT NULL REFERENCES tasks,
  text        TEXT NOT NULL,
  done        INTEGER NOT NULL DEFAULT 0,
  promoted_to INTEGER REFERENCES subtasks,
  position    REAL NOT NULL
);

CREATE TABLE deps (
  sub_id     INTEGER NOT NULL REFERENCES subtasks,
  depends_on INTEGER NOT NULL REFERENCES subtasks,
  until      TEXT NOT NULL DEFAULT 'Done',
  PRIMARY KEY (sub_id, depends_on)
);

CREATE TABLE prs (
  id           INTEGER PRIMARY KEY,
  task_id      INTEGER NOT NULL REFERENCES tasks,
  sub_id       INTEGER REFERENCES subtasks,
  repo         TEXT NOT NULL,
  number       INTEGER NOT NULL,
  url          TEXT NOT NULL,
  state        TEXT NOT NULL,
  head         TEXT NOT NULL,
  merge_commit TEXT NOT NULL DEFAULT '',
  ci           TEXT NOT NULL DEFAULT 'none',
  open_threads INTEGER NOT NULL DEFAULT 0,
  source       TEXT NOT NULL,
  seen_at      TEXT NOT NULL,
  UNIQUE (repo, number)
);

CREATE TABLE commits (
  id        INTEGER PRIMARY KEY,
  task_id   INTEGER NOT NULL REFERENCES tasks,
  sub_id    INTEGER NOT NULL REFERENCES subtasks,
  repo      TEXT NOT NULL,
  sha       TEXT NOT NULL,
  branch    TEXT NOT NULL,
  pushed_at TEXT NOT NULL,
  UNIQUE (sub_id, repo)
);

CREATE TABLE runs (
  id         INTEGER PRIMARY KEY,
  sub_id     INTEGER NOT NULL REFERENCES subtasks,
  stage      TEXT NOT NULL,
  mode       TEXT NOT NULL,
  agent      TEXT NOT NULL,
  terminal   TEXT NOT NULL DEFAULT '',
  session    TEXT NOT NULL DEFAULT '',
  status     TEXT NOT NULL,
  outcome    TEXT NOT NULL DEFAULT '',
  summary    TEXT NOT NULL DEFAULT '',
  started_at TEXT NOT NULL,
  ended_at   TEXT
);

CREATE UNIQUE INDEX runs_one_active ON runs(sub_id) WHERE status = 'running';

CREATE TABLE requests (
  id          INTEGER PRIMARY KEY,
  task_id     INTEGER NOT NULL REFERENCES tasks,
  sub_id      INTEGER REFERENCES subtasks,
  run_id      INTEGER REFERENCES runs,
  kind        TEXT NOT NULL,
  text        TEXT NOT NULL,
  dedupe      TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'open',
  answer      TEXT,
  created_at  TEXT NOT NULL,
  answered_at TEXT
);

CREATE TABLE events (
  id      INTEGER PRIMARY KEY,
  task_id INTEGER REFERENCES tasks,
  sub_id  INTEGER REFERENCES subtasks,
  at      TEXT NOT NULL,
  actor   TEXT NOT NULL,
  type    TEXT NOT NULL,
  payload TEXT NOT NULL
);

CREATE INDEX events_task ON events(task_id, id);

CREATE TABLE trusted_repos (
  path TEXT PRIMARY KEY,
  at   TEXT NOT NULL
);
