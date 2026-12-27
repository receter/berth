// Package state is the worker's database: projects, ports, deploys and the
// audit log. Only the worker opens it.
package state

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/receter/berth/internal/api"

	_ "modernc.org/sqlite" // SQLite driver that needs no C compiler
)

// Ports that projects are given on 127.0.0.1.
const (
	PortMin = 20000
	PortMax = 20999
)

// Deploy states.
const (
	Running   = api.DeployRunning
	Succeeded = api.DeploySucceeded
	Failed    = api.DeployFailed
)

var ErrNotFound = errors.New("not found")

const schema = `
CREATE TABLE IF NOT EXISTS projects (
	name        TEXT PRIMARY KEY,
	repo        TEXT NOT NULL,
	hostname    TEXT NOT NULL UNIQUE,
	port        INTEGER NOT NULL UNIQUE,
	dir         TEXT NOT NULL,
	public_key  TEXT NOT NULL,
	live_commit TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS deploys (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	project     TEXT NOT NULL,
	status      TEXT NOT NULL,
	step        TEXT NOT NULL,
	commit_sha  TEXT NOT NULL DEFAULT '',
	error       TEXT NOT NULL DEFAULT '',
	missing     TEXT NOT NULL DEFAULT '[]',
	log         TEXT NOT NULL DEFAULT '',
	started_at  TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS deploys_project ON deploys (project, id);
CREATE TABLE IF NOT EXISTS domains (
	domain   TEXT PRIMARY KEY,
	added_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS audit (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	at      TEXT NOT NULL,
	source  TEXT NOT NULL,
	action  TEXT NOT NULL,
	project TEXT NOT NULL,
	result  TEXT NOT NULL,
	detail  TEXT NOT NULL DEFAULT ''
);`

type Project struct {
	Name       string
	Repo       string
	Hostname   string
	Port       int
	Dir        string // the project folder; the checkout is in Dir/repo
	PublicKey  string
	LiveCommit string // the commit of the containers that were last started
	CreatedAt  string
}

type Deploy struct {
	ID         int64
	Project    string
	Status     string
	Step       string
	Commit     string
	Error      string
	Missing    []string // .env names without a value, if that stopped the deploy
	Log        string
	StartedAt  string
	FinishedAt string
}

type DB struct{ db *sql.DB }

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// Open opens the database, creating it readable by its owner only.
func Open(path string) (*DB, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// One connection keeps writes in order without any locking of our own.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("state database: %w", err)
	}
	return &DB{db}, nil
}

func (d *DB) Close() error { return d.db.Close() }

// AddDomain registers a domain. Adding one twice changes nothing.
func (d *DB) AddDomain(domain string) error {
	_, err := d.db.Exec(`INSERT OR IGNORE INTO domains (domain, added_at) VALUES (?, ?)`, domain, now())
	return err
}

// Domains returns the registered domains, sorted.
func (d *DB) Domains() ([]string, error) {
	rows, err := d.db.Query(`SELECT domain FROM domains ORDER BY domain`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// FreePort returns the lowest port no project holds.
func (d *DB) FreePort() (int, error) {
	rows, err := d.db.Query(`SELECT port FROM projects`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	used := map[int]bool{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return 0, err
		}
		used[p] = true
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for p := PortMin; p <= PortMax; p++ {
		if !used[p] {
			return p, nil
		}
	}
	return 0, fmt.Errorf("all ports from %d to %d are in use", PortMin, PortMax)
}

// CreateProject saves a new project. The name, hostname and port must all be
// unused; the database enforces it.
func (d *DB) CreateProject(p Project) error {
	_, err := d.db.Exec(
		`INSERT INTO projects (name, repo, hostname, port, dir, public_key, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.Repo, p.Hostname, p.Port, p.Dir, p.PublicKey, now())
	return err
}

const projectColumns = `name, repo, hostname, port, dir, public_key, live_commit, created_at`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	err := row.Scan(&p.Name, &p.Repo, &p.Hostname, &p.Port, &p.Dir, &p.PublicKey, &p.LiveCommit, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func (d *DB) Project(name string) (Project, error) {
	return scanProject(d.db.QueryRow(`SELECT `+projectColumns+` FROM projects WHERE name = ?`, name))
}

// HostnameOwner returns the name of the project that uses a hostname, or ""
// if it is free.
func (d *DB) HostnameOwner(hostname string) (string, error) {
	var name string
	err := d.db.QueryRow(`SELECT name FROM projects WHERE hostname = ?`, hostname).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

func (d *DB) Projects() ([]Project, error) {
	rows, err := d.db.Query(`SELECT ` + projectColumns + ` FROM projects ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) SetLiveCommit(name, commit string) error {
	_, err := d.db.Exec(`UPDATE projects SET live_commit = ? WHERE name = ?`, commit, name)
	return err
}

// DeleteProject removes a project and its deploy history. The audit log
// keeps the record that it existed.
func (d *DB) DeleteProject(name string) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM deploys WHERE project = ?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM projects WHERE name = ?`, name); err != nil {
		return err
	}
	return tx.Commit()
}

// StartDeploy records a new running deploy and returns its ID.
func (d *DB) StartDeploy(project, step string) (int64, error) {
	res, err := d.db.Exec(`INSERT INTO deploys (project, status, step, started_at) VALUES (?, ?, ?, ?)`,
		project, Running, step, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) SetDeployStep(id int64, step string) error {
	_, err := d.db.Exec(`UPDATE deploys SET step = ? WHERE id = ?`, step, id)
	return err
}

func (d *DB) SetDeployCommit(id int64, commit string) error {
	_, err := d.db.Exec(`UPDATE deploys SET commit_sha = ? WHERE id = ?`, commit, id)
	return err
}

// FinishDeploy saves the result. The log must already be masked.
func (d *DB) FinishDeploy(id int64, status, errText string, missing []string, log string) error {
	if missing == nil {
		missing = []string{}
	}
	names, err := json.Marshal(missing)
	if err != nil {
		return err
	}
	_, err = d.db.Exec(`UPDATE deploys SET status = ?, error = ?, missing = ?, log = ?, finished_at = ? WHERE id = ?`,
		status, errText, string(names), log, now(), id)
	return err
}

// LastDeploy returns a project's most recent deploy, or ErrNotFound.
func (d *DB) LastDeploy(project string) (Deploy, error) {
	var dp Deploy
	var missing string
	err := d.db.QueryRow(
		`SELECT id, project, status, step, commit_sha, error, missing, log, started_at, finished_at
		 FROM deploys WHERE project = ? ORDER BY id DESC LIMIT 1`, project).
		Scan(&dp.ID, &dp.Project, &dp.Status, &dp.Step, &dp.Commit, &dp.Error, &missing, &dp.Log, &dp.StartedAt, &dp.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return dp, ErrNotFound
	}
	if err != nil {
		return dp, err
	}
	if err := json.Unmarshal([]byte(missing), &dp.Missing); err != nil {
		return dp, err
	}
	return dp, nil
}

// FailInterrupted marks deploys that were running when the worker stopped.
// It returns how many there were.
func (d *DB) FailInterrupted() (int64, error) {
	res, err := d.db.Exec(`UPDATE deploys SET status = ?, error = ?, finished_at = ? WHERE status = ?`,
		Failed, "interrupted: the worker stopped during this deploy", now(), Running)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Audit records one action. detail must never hold a secret value.
func (d *DB) Audit(source, action, project, result, detail string) error {
	_, err := d.db.Exec(`INSERT INTO audit (at, source, action, project, result, detail) VALUES (?, ?, ?, ?, ?, ?)`,
		now(), source, action, project, result, detail)
	return err
}
