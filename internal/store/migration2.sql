-- A task's pipeline: on while finished_at is NULL; a finished one stays only to close subtasks at Done.
CREATE TABLE pipelines (
  task_id     INTEGER PRIMARY KEY REFERENCES tasks,
  until       TEXT NOT NULL DEFAULT '',
  max_agents  INTEGER NOT NULL DEFAULT 0,
  close_done  INTEGER NOT NULL DEFAULT 0,
  started_at  TEXT NOT NULL,
  finished_at TEXT
);

-- The final subtask starts once the others got to the pipeline's stage: it sums the task up.
ALTER TABLE subtasks ADD COLUMN final INTEGER NOT NULL DEFAULT 0;
