// Package store persists runs, compressed original output (blobs), digests and
// the FTS5 index in a single local SQLite database.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // pure-Go SQLite driver with FTS5
)

// ErrNotFound is returned when a run id does not exist.
var ErrNotFound = errors.New("run not found")

// Store wraps the SQLite database.
type Store struct {
	db   *sql.DB
	fts  bool
	path string
	home string
}

// Open opens (creating if needed) the database under home. The directory is
// created with 0700 and the database file with 0600 on platforms that honour
// POSIX permissions.
func Open(home string) (*Store, error) {
	abs, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	_ = os.Chmod(abs, 0o700)

	p := filepath.Join(abs, "outgist.db")
	dsn := "file:" + filepath.ToSlash(p) + "?_pragma=busy_timeout(2000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// modernc's driver is safe for concurrent use, but a single connection
	// keeps write ordering deterministic and avoids SQLITE_BUSY inside the
	// process. Cross-process writers coordinate via WAL + busy_timeout.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database %s: %w", p, err)
	}
	_ = os.Chmod(p, 0o600)

	s := &Store{db: db, path: p, home: abs}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the underlying handle for aggregate queries in the stats package.
func (s *Store) DB() *sql.DB { return s.db }

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// Home returns the data directory.
func (s *Store) Home() string { return s.home }

// HasFTS reports whether the FTS5 virtual table is available.
func (s *Store) HasFTS() bool { return s.fts }

const schemaSQL = `
CREATE TABLE IF NOT EXISTS runs (
  id             TEXT PRIMARY KEY,
  ts             INTEGER NOT NULL,
  cmd            TEXT    NOT NULL,
  cwd            TEXT,
  label          TEXT,
  exit_code      INTEGER,
  duration_ms    INTEGER,
  raw_bytes      INTEGER,
  raw_lines      INTEGER,
  digest_bytes   INTEGER,
  est_raw_tokens INTEGER,
  digest_tokens  INTEGER,
  mode           TEXT,
  kind           TEXT,
  reducer_stats  TEXT
);
CREATE TABLE IF NOT EXISTS blobs (
  run_id TEXT    NOT NULL,
  seq    INTEGER NOT NULL,
  zdata  BLOB    NOT NULL,
  PRIMARY KEY (run_id, seq)
);
CREATE TABLE IF NOT EXISTS digests (
  run_id TEXT PRIMARY KEY,
  body   TEXT NOT NULL,
  facts  TEXT
);
CREATE TABLE IF NOT EXISTS meta (k TEXT PRIMARY KEY, v TEXT);
CREATE INDEX IF NOT EXISTS idx_runs_ts ON runs(ts);
`

const ftsSQL = `CREATE VIRTUAL TABLE IF NOT EXISTS lines_fts USING fts5(
  text,
  run_id  UNINDEXED,
  line_no UNINDEXED,
  tokenize = 'unicode61'
);`

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	if _, err := s.db.Exec(ftsSQL); err != nil {
		// The design's fallback is recall-by-scan only. Remember that FTS is
		// unavailable instead of failing the whole store.
		s.fts = false
	} else {
		s.fts = true
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO meta(k, v) VALUES ('schema_version', '1')`); err != nil {
		return fmt.Errorf("write meta: %w", err)
	}
	return nil
}
