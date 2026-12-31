package store

import (
	"database/sql"
	"errors"
	"time"
)

// Pipeline of a task: Until — the stage every subtask has to reach, empty — the last one; MaxAgents 0 — no
// limit of its own; CloseDone — close a subtask's tabs and worktrees once it is Done.
type Pipeline struct {
	TaskID     int64
	Until      string
	MaxAgents  int
	CloseDone  bool
	StartedAt  time.Time
	FinishedAt *time.Time
}

func (p Pipeline) On() bool { return p.FinishedAt == nil }

const pipelineCols = `task_id, until, max_agents, close_done, started_at, finished_at`

func (t *Tx) Pipelines() ([]Pipeline, error) {
	rows, err := t.query(`SELECT p.` + pipelineCols + ` FROM pipelines p JOIN tasks t ON t.id = p.task_id ORDER BY t.rank`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Pipeline
	for rows.Next() {
		p, err := scanPipeline(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (t *Tx) PipelineOf(taskID int64) (Pipeline, error) {
	return scanPipeline(t.queryRow(`SELECT `+pipelineCols+` FROM pipelines WHERE task_id = ?`, taskID))
}

func scanPipeline(row interface{ Scan(...any) error }) (Pipeline, error) {
	var p Pipeline
	var started string
	var finished sql.NullString
	err := row.Scan(&p.TaskID, &p.Until, &p.MaxAgents, &p.CloseDone, &started, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	p.StartedAt, p.FinishedAt = parseTime(started), scanNullTime(finished)
	return p, err
}

// SetPipeline turns the pipeline on or changes its settings; a running one keeps its start time.
func (t *Tx) SetPipeline(p Pipeline) error {
	_, err := t.exec(`INSERT INTO pipelines(task_id, until, max_agents, close_done, started_at) VALUES(?, ?, ?, ?, ?)
 ON CONFLICT(task_id) DO UPDATE SET until = excluded.until, max_agents = excluded.max_agents, close_done = excluded.close_done,
 started_at = CASE WHEN finished_at IS NULL THEN started_at ELSE excluded.started_at END, finished_at = NULL`,
		p.TaskID, p.Until, p.MaxAgents, p.CloseDone, fmtTime(t.now))
	return err
}

func (t *Tx) FinishPipeline(taskID int64) error {
	_, err := t.exec(`UPDATE pipelines SET finished_at = ? WHERE task_id = ?`, fmtTime(t.now), taskID)
	return err
}

func (t *Tx) DropPipeline(taskID int64) (bool, error) {
	res, err := t.exec(`DELETE FROM pipelines WHERE task_id = ?`, taskID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
