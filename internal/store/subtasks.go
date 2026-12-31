package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
)

type Subtask struct {
	ID             int64
	TaskID         int64
	Suffix         string
	Title          string
	Route          string
	Stage          string
	Phase          model.Phase
	Status         model.SubStatus
	StageEnteredAt time.Time
	Skipped        []string
	Repo           string
	Branch         string
	Worktree       string
	Space          string // Herdr app space with the subtask's agent tabs
	Note           string // what was decided on the subtask: goes into agent briefs
	CheckText      string
	CheckTemplate  string
	DeployedAt     *time.Time
	Rank           float64
	Final          bool // waits for all the others and sums the task up
}

const subCols = `id, task_id, suffix, title, route, stage, phase, status, stage_entered_at, skipped, repo, branch, worktree,
	check_text, check_template, deployed_at, rank, space, note, final`

func scanSub(row interface{ Scan(...any) error }) (Subtask, error) {
	var s Subtask
	var entered, skipped string
	var deployed sql.NullString
	err := row.Scan(&s.ID, &s.TaskID, &s.Suffix, &s.Title, &s.Route, &s.Stage, &s.Phase, &s.Status, &entered, &skipped,
		&s.Repo, &s.Branch, &s.Worktree, &s.CheckText, &s.CheckTemplate, &deployed, &s.Rank, &s.Space, &s.Note, &s.Final)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	if err != nil {
		return s, err
	}
	s.StageEnteredAt = parseTime(entered)
	s.DeployedAt = scanNullTime(deployed)
	if err := json.Unmarshal([]byte(skipped), &s.Skipped); err != nil {
		return s, fmt.Errorf("subtasks.skipped: %w", err)
	}
	return s, nil
}

func (t *Tx) InsertSub(s Subtask) (Subtask, error) {
	if s.Skipped == nil {
		s.Skipped = []string{}
	}
	skipped, _ := json.Marshal(s.Skipped)
	if err := t.queryRow(`SELECT COALESCE(MAX(rank), 0) + 1 FROM subtasks WHERE task_id = ?`, s.TaskID).Scan(&s.Rank); err != nil {
		return s, err
	}
	res, err := t.exec(`INSERT INTO subtasks (task_id, suffix, title, route, stage, phase, status, stage_entered_at, skipped, repo, rank, check_text, check_template, note, final)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.TaskID, s.Suffix, s.Title, s.Route, s.Stage, s.Phase, s.Status, fmtTime(t.now), string(skipped), s.Repo, s.Rank, s.CheckText, s.CheckTemplate, s.Note, s.Final)
	if err != nil {
		return s, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return s, err
	}
	return t.SubByID(id)
}

func (t *Tx) SubByID(id int64) (Subtask, error) {
	return scanSub(t.queryRow(`SELECT `+subCols+` FROM subtasks WHERE id = ?`, id))
}

func (t *Tx) SubBySuffix(taskID int64, suffix string) (Subtask, error) {
	s, err := scanSub(t.queryRow(`SELECT `+subCols+` FROM subtasks WHERE task_id = ? AND suffix = ?`, taskID, strings.ToLower(suffix)))
	if errors.Is(err, ErrNotFound) {
		return s, i18n.Errorf("subtask %s: %w", suffix, ErrNotFound)
	}
	return s, err
}

func (t *Tx) Subs(taskID int64) ([]Subtask, error) {
	rows, err := t.query(`SELECT `+subCols+` FROM subtasks WHERE task_id = ? ORDER BY rank`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subtask
	for rows.Next() {
		s, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// UpdateSubStage moves stage_entered_at only when the stage actually changes.
func (t *Tx) UpdateSubStage(s Subtask) error {
	_, err := t.exec(`UPDATE subtasks SET
		stage_entered_at = CASE WHEN stage != ? THEN ? ELSE stage_entered_at END,
		stage = ?, phase = ?, status = ? WHERE id = ?`,
		s.Stage, fmtTime(t.now), s.Stage, s.Phase, s.Status, s.ID)
	return err
}

func (t *Tx) UpdateSubCheck(id int64, text, template string) error {
	_, err := t.exec(`UPDATE subtasks SET check_text = ?, check_template = ? WHERE id = ?`, text, template, id)
	return err
}

func (t *Tx) UpdateSubDeployed(id int64, phase model.Phase, at time.Time) error {
	_, err := t.exec(`UPDATE subtasks SET phase = ?, deployed_at = ? WHERE id = ?`, phase, fmtTime(at), id)
	return err
}

type DepRow struct {
	SubID     int64
	DependsOn int64
	Until     string
}

func (t *Tx) AddDep(subID, dependsOn int64, until string) error {
	_, err := t.exec(`INSERT INTO deps (sub_id, depends_on, until) VALUES (?, ?, ?)
		ON CONFLICT (sub_id, depends_on) DO UPDATE SET until = excluded.until`, subID, dependsOn, until)
	return err
}

// DeleteDep returns false if there was no such dependency.
func (t *Tx) DeleteDep(subID, dependsOn int64) (bool, error) {
	res, err := t.exec(`DELETE FROM deps WHERE sub_id = ? AND depends_on = ?`, subID, dependsOn)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (t *Tx) Deps(subID int64) ([]DepRow, error) {
	return t.deps(`SELECT sub_id, depends_on, until FROM deps WHERE sub_id = ? ORDER BY depends_on`, subID)
}

// TaskDeps loads dependencies of all the task's subtasks in one query.
func (t *Tx) TaskDeps(taskID int64) ([]DepRow, error) {
	return t.deps(`SELECT d.sub_id, d.depends_on, d.until FROM deps d JOIN subtasks s ON s.id = d.sub_id
		WHERE s.task_id = ? ORDER BY d.sub_id, d.depends_on`, taskID)
}

func (t *Tx) deps(query string, arg int64) ([]DepRow, error) {
	rows, err := t.query(query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DepRow
	for rows.Next() {
		var d DepRow
		if err := rows.Scan(&d.SubID, &d.DependsOn, &d.Until); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type ChecklistItem struct {
	ID         int64
	TaskID     int64
	N          int
	Text       string
	Done       bool
	PromotedTo string
}

func (t *Tx) AddChecklist(taskID int64, text string) error {
	_, err := t.exec(`INSERT INTO checklist (task_id, text, position)
		VALUES (?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM checklist WHERE task_id = ?))`, taskID, text, taskID)
	return err
}

// Checklist numbers items from 1 by position: the CLI refers to them by that number.
func (t *Tx) Checklist(taskID int64) ([]ChecklistItem, error) {
	rows, err := t.query(`SELECT c.id, c.task_id, c.text, c.done, COALESCE(s.suffix, '') FROM checklist c
		LEFT JOIN subtasks s ON s.id = c.promoted_to WHERE c.task_id = ? ORDER BY c.position`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChecklistItem
	for rows.Next() {
		var c ChecklistItem
		if err := rows.Scan(&c.ID, &c.TaskID, &c.Text, &c.Done, &c.PromotedTo); err != nil {
			return nil, err
		}
		c.N = len(out) + 1
		out = append(out, c)
	}
	return out, rows.Err()
}

func (t *Tx) SetChecklistDone(id int64, done bool) error {
	_, err := t.exec(`UPDATE checklist SET done = ? WHERE id = ?`, done, id)
	return err
}

func (t *Tx) PromoteChecklist(id, subID int64) error {
	_, err := t.exec(`UPDATE checklist SET promoted_to = ? WHERE id = ?`, subID, id)
	return err
}

type Run struct {
	ID        int64
	SubID     int64
	Stage     string
	Mode      model.RunMode
	Agent     string
	Terminal  string
	Status    model.RunStatus
	Outcome   model.Outcome
	Summary   string
	StartedAt time.Time
	EndedAt   *time.Time
	Session   string
}

const runCols = `id, sub_id, stage, mode, agent, terminal, status, outcome, summary, started_at, session, ended_at`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var started string
	var ended sql.NullString
	err := row.Scan(&r.ID, &r.SubID, &r.Stage, &r.Mode, &r.Agent, &r.Terminal, &r.Status, &r.Outcome, &r.Summary, &started, &r.Session, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	r.StartedAt, r.EndedAt = parseTime(started), scanNullTime(ended)
	return r, err
}

func (t *Tx) InsertRun(r Run) (Run, error) {
	res, err := t.exec(`INSERT INTO runs (sub_id, stage, mode, agent, terminal, status, started_at, session) VALUES (?, ?, ?, ?, ?, 'running', ?, ?)`,
		r.SubID, r.Stage, r.Mode, r.Agent, r.Terminal, fmtTime(t.now), r.Session)
	if err != nil {
		return r, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return r, err
	}
	return scanRun(t.queryRow(`SELECT `+runCols+` FROM runs WHERE id = ?`, id))
}

func (t *Tx) ActiveRun(subID int64) (Run, error) {
	return scanRun(t.queryRow(`SELECT `+runCols+` FROM runs WHERE sub_id = ? AND status = 'running'`, subID))
}

func (t *Tx) RunByID(id int64) (Run, error) {
	return scanRun(t.queryRow(`SELECT `+runCols+` FROM runs WHERE id = ?`, id))
}

func (t *Tx) ActiveRuns() ([]Run, error) {
	rows, err := t.query(`SELECT ` + runCols + ` FROM runs WHERE status = 'running' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (t *Tx) FinishRun(id int64, status model.RunStatus, outcome model.Outcome, summary string) error {
	_, err := t.exec(`UPDATE runs SET status = ?, outcome = ?, summary = ?, ended_at = ? WHERE id = ?`,
		status, outcome, summary, fmtTime(t.now), id)
	return err
}

// ReviveRun marks a run running again: it was closed as lost, but the agent is actually working.
func (t *Tx) ReviveRun(id int64) error {
	_, err := t.exec(`UPDATE runs SET status = 'running', outcome = '', summary = '', ended_at = NULL WHERE id = ?`, id)
	return err
}

func (t *Tx) SetRunTerminal(id int64, terminal string) error {
	_, err := t.exec(`UPDATE runs SET terminal = ? WHERE id = ?`, terminal, id)
	return err
}

func (t *Tx) UpdateSubWorkspace(id int64, branch, worktree string, phase model.Phase) error {
	_, err := t.exec(`UPDATE subtasks SET branch = ?, worktree = ?, phase = ? WHERE id = ?`, branch, worktree, phase, id)
	return err
}

func (t *Tx) SetSubPhase(id int64, phase model.Phase) error {
	_, err := t.exec(`UPDATE subtasks SET phase = ? WHERE id = ?`, phase, id)
	return err
}

// SubByWorktree maps an agent's dir to its subtask: the agent calls tq from any of its worktrees.
func (t *Tx) SubByWorktree(dir string) (Subtask, error) {
	return scanSub(t.queryRow(`SELECT `+subCols+` FROM subtasks WHERE id = (
		SELECT sub_id FROM (SELECT id AS sub_id, worktree AS path FROM subtasks WHERE worktree != ''
			UNION ALL SELECT sub_id, path FROM sub_worktrees)
		WHERE ? = path OR ? LIKE path || '/%' ORDER BY length(path) DESC LIMIT 1)`, dir, dir))
}

// Worktree is a subtask's working copy in one of its repositories.
type Worktree struct {
	SubID int64
	Repo  string
	Path  string
}

func (t *Tx) AddSubWorktree(w Worktree) error {
	_, err := t.exec(`INSERT OR IGNORE INTO sub_worktrees (sub_id, repo, path) VALUES (?, ?, ?)`, w.SubID, w.Repo, w.Path)
	return err
}

func (t *Tx) DeleteSubWorktrees(subID int64) error {
	_, err := t.exec(`DELETE FROM sub_worktrees WHERE sub_id = ?`, subID)
	return err
}

// TaskWorktrees: subtask → its extra worktrees in the order they were added.
func (t *Tx) TaskWorktrees(taskID int64) (map[int64][]Worktree, error) {
	rows, err := t.query(`SELECT w.sub_id, w.repo, w.path FROM sub_worktrees w JOIN subtasks s ON s.id = w.sub_id
		WHERE s.task_id = ? ORDER BY w.rowid`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Worktree{}
	for rows.Next() {
		var w Worktree
		if err := rows.Scan(&w.SubID, &w.Repo, &w.Path); err != nil {
			return nil, err
		}
		out[w.SubID] = append(out[w.SubID], w)
	}
	return out, rows.Err()
}

func (t *Tx) SetSubRepo(id int64, repo string) error {
	_, err := t.exec(`UPDATE subtasks SET repo = ? WHERE id = ?`, repo, id)
	return err
}

// LatestRuns: subtask → its latest run.
func (t *Tx) LatestRuns(taskID int64) (map[int64]Run, error) {
	rows, err := t.query(`SELECT `+runCols+` FROM runs WHERE id IN (
		SELECT MAX(r.id) FROM runs r JOIN subtasks s ON s.id = r.sub_id WHERE s.task_id = ? GROUP BY r.sub_id)`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out[r.SubID] = r
	}
	return out, rows.Err()
}

func (t *Tx) TrustRepo(path string) error {
	_, err := t.exec(`INSERT INTO trusted_repos (path, at) VALUES (?, ?) ON CONFLICT (path) DO NOTHING`, path, fmtTime(t.now))
	return err
}

func (t *Tx) RepoTrusted(path string) (bool, error) {
	var n int
	err := t.queryRow(`SELECT COUNT(*) FROM trusted_repos WHERE path = ?`, path).Scan(&n)
	return n > 0, err
}

func (t *Tx) SubHasPR(subID int64) (bool, error) {
	var n int
	err := t.queryRow(`SELECT COUNT(*) FROM prs WHERE sub_id = ?`, subID).Scan(&n)
	return n > 0, err
}

func (t *Tx) SubRuns(subID int64) ([]Run, error) {
	rows, err := t.query(`SELECT `+runCols+` FROM runs WHERE sub_id = ? ORDER BY id`, subID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (t *Tx) SetRunSession(id int64, session string) error {
	_, err := t.exec(`UPDATE runs SET session = ? WHERE id = ?`, session, id)
	return err
}

// CountRounds counts "changes" runs of the stage since my last decision on the round limit: the run its request
// was opened on.
func (t *Tx) CountRounds(subID int64, stage string) (int, error) {
	var n int
	err := t.queryRow(`SELECT COUNT(*) FROM runs WHERE sub_id = ? AND stage = ? AND outcome = ?
		AND id > COALESCE((SELECT MAX(run_id) FROM requests WHERE sub_id = ? AND kind = ?), 0)`,
		subID, stage, model.Changes, subID, model.ReqRounds).Scan(&n)
	return n, err
}

func (t *Tx) SetSubSpace(id int64, space string) error {
	_, err := t.exec(`UPDATE subtasks SET space = ? WHERE id = ?`, space, id)
	return err
}

func (t *Tx) SetSubNote(id int64, note string) error {
	_, err := t.exec(`UPDATE subtasks SET note = ? WHERE id = ?`, note, id)
	return err
}

func (t *Tx) SetSubRank(id int64, rank float64) error {
	_, err := t.exec(`UPDATE subtasks SET rank = ? WHERE id = ?`, rank, id)
	return err
}

func (t *Tx) SetSubFinal(id int64, final bool) error {
	_, err := t.exec(`UPDATE subtasks SET final = ? WHERE id = ?`, final, id)
	return err
}

func (t *Tx) SetSubTitle(id int64, title string) error {
	_, err := t.exec(`UPDATE subtasks SET title = ? WHERE id = ?`, title, id)
	return err
}

// SetSubRoute changes route and skips; the stage changes via UpdateSubStage in the same transaction.
func (t *Tx) SetSubRoute(id int64, route string, skipped []string) error {
	if skipped == nil {
		skipped = []string{}
	}
	b, _ := json.Marshal(skipped)
	_, err := t.exec(`UPDATE subtasks SET route = ?, skipped = ? WHERE id = ?`, route, string(b), id)
	return err
}

// ChecklistSpec is an item for ReplaceChecklist; PromotedTo is a subtask id or 0.
type ChecklistSpec struct {
	Text       string
	Done       bool
	PromotedTo int64
}

// ReplaceChecklist rewrites the whole task checklist in the given order.
func (t *Tx) ReplaceChecklist(taskID int64, items []ChecklistSpec) error {
	if _, err := t.exec(`DELETE FROM checklist WHERE task_id = ?`, taskID); err != nil {
		return err
	}
	for i, c := range items {
		var promoted any
		if c.PromotedTo != 0 {
			promoted = c.PromotedTo
		}
		if _, err := t.exec(`INSERT INTO checklist (task_id, text, done, promoted_to, position) VALUES (?, ?, ?, ?, ?)`,
			taskID, c.Text, c.Done, promoted, i+1); err != nil {
			return err
		}
	}
	return nil
}
