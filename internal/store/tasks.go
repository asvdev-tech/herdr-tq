package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
)

type Task struct {
	ID           int64
	LocalKey     string
	Ticket       string
	Title        string
	Profile      string
	Status       model.TaskStatus
	PausedUntil  *time.Time
	PauseReason  string
	Rank         float64
	LastActivity time.Time
	TicketStatus string
	// The task's agent session: its tab and space in Herdr app.
	SessionTerminal string
	SessionSpace    string
	Dir             string // empty — not created yet
}

// Key is the ticket key if any, otherwise the local one.
func (t Task) Key() string {
	if t.Ticket != "" {
		return t.Ticket
	}
	return t.LocalKey
}

const taskCols = `id, local_key, ticket, title, profile, status, paused_until, pause_reason, rank, last_activity, created_at, updated_at, ticket_status, session_terminal, session_space, dir`

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var ticket, paused sql.NullString
	var last, created, updated string
	err := row.Scan(&t.ID, &t.LocalKey, &ticket, &t.Title, &t.Profile, &t.Status, &paused, &t.PauseReason, &t.Rank, &last, &created, &updated, &t.TicketStatus, &t.SessionTerminal, &t.SessionSpace, &t.Dir)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.Ticket = ticket.String
	t.PausedUntil = scanNullTime(paused)
	t.LastActivity = parseTime(last)
	return t, nil
}

func (t *Tx) InsertTask(title, ticket, profile string) (Task, error) {
	var next int64
	if err := t.queryRow(`SELECT COALESCE(MAX(id), 0) + 1 FROM tasks`).Scan(&next); err != nil {
		return Task{}, err
	}
	var rank float64
	if err := t.queryRow(`SELECT COALESCE(MAX(rank), 0) + 1 FROM tasks`).Scan(&rank); err != nil {
		return Task{}, err
	}
	now := fmtTime(t.now)
	_, err := t.exec(`INSERT INTO tasks (id, local_key, ticket, title, profile, rank, last_activity, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		next, fmt.Sprintf("L-%d", next), nullString(ticket), title, profile, rank, now, now, now)
	if err != nil {
		return Task{}, err
	}
	return t.TaskByID(next)
}

func (t *Tx) TaskByID(id int64) (Task, error) {
	return scanTask(t.queryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
}

// TaskByRef finds a task by local key, ticket key or number (12 = L-12).
func (t *Tx) TaskByRef(ref string) (Task, error) {
	ref = strings.TrimSpace(ref)
	if n, err := strconv.ParseInt(ref, 10, 64); err == nil {
		return t.TaskByID(n)
	}
	up := strings.ToUpper(ref)
	task, err := scanTask(t.queryRow(`SELECT `+taskCols+` FROM tasks WHERE local_key = ? OR upper(ticket) = ?`, up, up))
	if errors.Is(err, ErrNotFound) {
		return task, i18n.Errorf("task %s: %w", ref, ErrNotFound)
	}
	return task, err
}

func (t *Tx) TaskByTicket(key string) (Task, error) {
	return scanTask(t.queryRow(`SELECT `+taskCols+` FROM tasks WHERE upper(ticket) = ?`, strings.ToUpper(key)))
}

func (t *Tx) ActiveTaskByTitle(title string) (Task, error) {
	return scanTask(t.queryRow(`SELECT `+taskCols+` FROM tasks WHERE title = ? AND ticket IS NULL AND status != 'done'`, title))
}

func (t *Tx) Tasks(includeDone bool) ([]Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks`
	if !includeDone {
		q += ` WHERE status != 'done'`
	}
	rows, err := t.query(q + ` ORDER BY rank`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (t *Tx) UpdateTask(task Task) error {
	_, err := t.exec(`UPDATE tasks SET ticket = ?, title = ?, profile = ?, status = ?, paused_until = ?, pause_reason = ?, rank = ?, updated_at = ? WHERE id = ?`,
		nullString(task.Ticket), task.Title, task.Profile, task.Status, nullTime(task.PausedUntil), task.PauseReason, task.Rank, fmtTime(t.now), task.ID)
	return err
}

type Event struct {
	ID      int64     `json:"id"`
	At      time.Time `json:"at"`
	Sub     string    `json:"sub,omitempty"`
	Actor   string    `json:"actor"`
	Type    string    `json:"type"`
	Payload string    `json:"payload"`
}

// AddEvent also bumps the task's last_activity, which "forgotten" is counted from.
func (t *Tx) AddEvent(taskID int64, subID *int64, actor, typ, payload string) error {
	now := fmtTime(t.now)
	if payload == "" {
		payload = "{}"
	}
	if _, err := t.exec(`INSERT INTO events (task_id, sub_id, at, actor, type, payload) VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, subID, now, actor, typ, payload); err != nil {
		return err
	}
	_, err := t.exec(`UPDATE tasks SET last_activity = ?, updated_at = ? WHERE id = ?`, now, now, taskID)
	return err
}

func (t *Tx) Events(taskID int64, limit int) ([]Event, error) {
	rows, err := t.query(`SELECT e.id, e.at, COALESCE(s.suffix, ''), e.actor, e.type, e.payload
		FROM events e LEFT JOIN subtasks s ON s.id = e.sub_id WHERE e.task_id = ? ORDER BY e.id DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var at string
		if err := rows.Scan(&e.ID, &at, &e.Sub, &e.Actor, &e.Type, &e.Payload); err != nil {
			return nil, err
		}
		e.At = parseTime(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (t *Tx) SetTaskDir(taskID int64, dir string) error {
	_, err := t.exec(`UPDATE tasks SET dir = ? WHERE id = ?`, dir, taskID)
	return err
}

// SetTaskSession: empty values mean no session.
func (t *Tx) SetTaskSession(taskID int64, terminal, space string) error {
	_, err := t.exec(`UPDATE tasks SET session_terminal = ?, session_space = ? WHERE id = ?`, terminal, space, taskID)
	return err
}

type PR struct {
	Sub         string `json:"-"`
	Head        string `json:"head"`
	Repo        string `json:"repo"`
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"`
	CI          string `json:"ci"`
	OpenThreads int    `json:"open_threads"`
	MergeCommit string `json:"merge_commit,omitempty"`
}

func (t *Tx) PRs(taskID int64) ([]PR, error) {
	rows, err := t.query(`SELECT COALESCE(s.suffix, ''), p.repo, p.number, p.url, p.state, p.head, p.ci, p.open_threads, p.merge_commit
		FROM prs p LEFT JOIN subtasks s ON s.id = p.sub_id WHERE p.task_id = ? ORDER BY p.repo, p.number`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PR
	for rows.Next() {
		var p PR
		if err := rows.Scan(&p.Sub, &p.Repo, &p.Number, &p.URL, &p.State, &p.Head, &p.CI, &p.OpenThreads, &p.MergeCommit); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type Request struct {
	ID        int64             `json:"id"`
	Sub       string            `json:"sub,omitempty"`
	Kind      model.RequestKind `json:"kind"`
	Tone      model.Tone        `json:"tone"`
	Text      string            `json:"text"`
	CreatedAt time.Time         `json:"created_at"`
}

func (t *Tx) OpenRequests(taskID int64) ([]Request, error) {
	rows, err := t.query(`SELECT r.id, COALESCE(s.suffix, ''), r.kind, r.text, r.created_at
		FROM requests r LEFT JOIN subtasks s ON s.id = r.sub_id WHERE r.task_id = ? AND r.status = 'open' ORDER BY r.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		var r Request
		var at string
		if err := rows.Scan(&r.ID, &r.Sub, &r.Kind, &r.Text, &at); err != nil {
			return nil, err
		}
		r.CreatedAt, r.Tone = parseTime(at), r.Kind.Tone()
		out = append(out, r)
	}
	return out, rows.Err()
}

// CancelSubRequests closes a subtask's open requests: they were about the stage it left.
func (t *Tx) CancelSubRequests(subID int64) (int64, error) {
	res, err := t.exec(`UPDATE requests SET status = 'cancelled', answered_at = ? WHERE sub_id = ? AND status = 'open'`, fmtTime(t.now), subID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type RequestRef struct {
	ID     int64
	TaskID int64
	SubID  *int64
	RunID  *int64
	Kind   model.RequestKind
	Status string
}

func (t *Tx) RequestByID(id int64) (RequestRef, error) {
	var r RequestRef
	var sub sql.NullInt64
	var run sql.NullInt64
	err := t.queryRow(`SELECT id, task_id, sub_id, run_id, kind, status FROM requests WHERE id = ?`, id).Scan(&r.ID, &r.TaskID, &sub, &run, &r.Kind, &r.Status)
	if run.Valid {
		r.RunID = &run.Int64
	}
	if errors.Is(err, sql.ErrNoRows) {
		return r, i18n.Errorf("request %d: %w", id, ErrNotFound)
	}
	if sub.Valid {
		r.SubID = &sub.Int64
	}
	return r, err
}

func (t *Tx) AnswerRequest(id int64, answer string) error {
	_, err := t.exec(`UPDATE requests SET status = 'answered', answer = ?, answered_at = ? WHERE id = ?`, answer, fmtTime(t.now), id)
	return err
}

// UpsertPR keeps the subtask link when the new fact does not know it.
func (t *Tx) UpsertPR(taskID int64, subID *int64, p PR, source string) error {
	_, err := t.exec(`INSERT INTO prs (task_id, sub_id, repo, number, url, state, head, ci, open_threads, source, seen_at, merge_commit)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (repo, number) DO UPDATE SET
			sub_id = COALESCE(excluded.sub_id, prs.sub_id), url = excluded.url, state = excluded.state,
			head = excluded.head, ci = excluded.ci, open_threads = excluded.open_threads,
			seen_at = excluded.seen_at, merge_commit = COALESCE(NULLIF(excluded.merge_commit, ''), prs.merge_commit)`,
		taskID, subID, p.Repo, p.Number, p.URL, p.State, p.Head, p.CI, p.OpenThreads, source, fmtTime(t.now), p.MergeCommit)
	return err
}

// OpenRequestOnce does not repeat an open request of the same kind, and with dedupe not a closed one
// either (e.g. "Handled" for CI on the same commit).
func (t *Tx) OpenRequestOnce(taskID int64, subID *int64, kind model.RequestKind, text, dedupe string) (bool, error) {
	var n int
	if err := t.queryRow(`SELECT COUNT(*) FROM requests WHERE task_id = ? AND sub_id IS ? AND kind = ?
		AND (status = 'open' OR (? != '' AND dedupe = ?))`,
		taskID, subID, kind, dedupe, dedupe).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	_, err := t.exec(`INSERT INTO requests (task_id, sub_id, kind, text, dedupe, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, subID, kind, text, dedupe, fmtTime(t.now))
	return err == nil, err
}

// OpenKeyedRequest opens a request unless the task has ever had one with this dedupe, open or closed.
func (t *Tx) OpenKeyedRequest(taskID int64, subID *int64, kind model.RequestKind, text, dedupe string) (bool, error) {
	var n int
	if err := t.queryRow(`SELECT COUNT(*) FROM requests WHERE task_id = ? AND dedupe = ?`, taskID, dedupe).Scan(&n); err != nil || n > 0 {
		return false, err
	}
	_, err := t.exec(`INSERT INTO requests (task_id, sub_id, kind, text, dedupe, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, subID, kind, text, dedupe, fmtTime(t.now))
	return err == nil, err
}

// CloseRequestsExcept closes the task's open requests of these kinds whose dedupe is not in keep; with
// subID — only those of that subtask.
func (t *Tx) CloseRequestsExcept(taskID int64, subID *int64, kinds []model.RequestKind, keep []string) error {
	k, _ := json.Marshal(kinds)
	d, _ := json.Marshal(keep)
	_, err := t.exec(`UPDATE requests SET status = 'cancelled', answered_at = ?
		WHERE task_id = ? AND (? IS NULL OR sub_id = ?) AND status = 'open'
		AND kind IN (SELECT value FROM json_each(?)) AND dedupe NOT IN (SELECT value FROM json_each(?))`,
		fmtTime(t.now), taskID, subID, subID, string(k), string(d))
	return err
}

func (t *Tx) CloseRequests(taskID int64, subID *int64, kind model.RequestKind) (int64, error) {
	res, err := t.exec(`UPDATE requests SET status = 'cancelled', answered_at = ? WHERE task_id = ? AND sub_id IS ? AND kind = ? AND status = 'open'`,
		fmtTime(t.now), taskID, subID, kind)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (t *Tx) InsertQuestion(taskID, subID, runID int64, text string) (int64, error) {
	res, err := t.exec(`INSERT INTO requests (task_id, sub_id, run_id, kind, text, created_at) VALUES (?, ?, ?, 'question', ?, ?)`,
		taskID, subID, runID, text, fmtTime(t.now))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// InsertRunRequest is a request about a run's outcome, tied to that run.
func (t *Tx) InsertRunRequest(taskID, subID, runID int64, kind model.RequestKind, text string) error {
	_, err := t.exec(`INSERT INTO requests (task_id, sub_id, run_id, kind, text, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, subID, runID, kind, text, fmtTime(t.now))
	return err
}

func (t *Tx) SetTicketStatus(taskID int64, status string) error {
	_, err := t.exec(`UPDATE tasks SET ticket_status = ? WHERE id = ?`, status, taskID)
	return err
}

// OpenRequest is the subtask's latest open request of this kind, or ErrNotFound.
func (t *Tx) OpenRequest(taskID, subID int64, kind model.RequestKind) (Request, error) {
	var r Request
	var at string
	err := t.queryRow(`SELECT id, kind, text, created_at FROM requests
		WHERE task_id = ? AND sub_id = ? AND kind = ? AND status = 'open' ORDER BY id DESC LIMIT 1`,
		taskID, subID, kind).Scan(&r.ID, &r.Kind, &r.Text, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	r.CreatedAt = parseTime(at)
	return r, err
}

// Commit is a subtask commit pushed without a PR to the default branch of repo (the origin URL).
type Commit struct {
	Sub    string `json:"-"`
	Repo   string `json:"repo"`
	SHA    string `json:"sha"`
	Branch string `json:"branch"`
}

// SetCommit: a new push to the same repository replaces the old commit, which it contains.
func (t *Tx) SetCommit(taskID, subID int64, c Commit) error {
	_, err := t.exec(`INSERT INTO commits (task_id, sub_id, repo, sha, branch, pushed_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (sub_id, repo) DO UPDATE SET sha = excluded.sha, branch = excluded.branch, pushed_at = excluded.pushed_at`,
		taskID, subID, c.Repo, c.SHA, c.Branch, fmtTime(t.now))
	return err
}

func (t *Tx) Commits(taskID int64) ([]Commit, error) {
	rows, err := t.query(`SELECT s.suffix, c.repo, c.sha, c.branch FROM commits c JOIN subtasks s ON s.id = c.sub_id
		WHERE c.task_id = ? ORDER BY c.repo`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Commit
	for rows.Next() {
		var c Commit
		if err := rows.Scan(&c.Sub, &c.Repo, &c.SHA, &c.Branch); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
