package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Run is a row of the runs table.
type Run struct {
	ID           string `json:"id"`
	TS           int64  `json:"ts"`
	Cmd          string `json:"cmd"`
	Cwd          string `json:"cwd,omitempty"`
	Label        string `json:"label,omitempty"`
	ExitCode     int    `json:"exit_code"`
	DurationMs   int64  `json:"duration_ms"`
	RawBytes     int64  `json:"raw_bytes"`
	RawLines     int64  `json:"raw_lines"`
	DigestBytes  int64  `json:"digest_bytes"`
	EstRawTokens int    `json:"est_raw_tokens"`
	DigestTokens int    `json:"digest_tokens"`
	Mode         string `json:"mode,omitempty"`
	Kind         string `json:"kind,omitempty"`
	ReducerStats string `json:"reducer_stats,omitempty"`
}

// Ratio returns the cut ratio in [0,1] for digest runs, 0 otherwise.
func (r Run) Ratio() float64 {
	if r.RawBytes <= 0 || r.Mode == "" || r.Mode == "passthrough" || r.Mode == "raw" {
		return 0
	}
	return 1 - float64(r.DigestBytes)/float64(r.RawBytes)
}

// RunUpdate carries the fields written when a run finishes.
type RunUpdate struct {
	ExitCode     int
	DurationMs   int64
	RawBytes     int64
	RawLines     int64
	DigestBytes  int64
	EstRawTokens int
	DigestTokens int
	Mode         string
	Kind         string
	ReducerStats string
	Label        string
}

// RandomRunID returns a 6 hex character id (not checked for uniqueness).
func RandomRunID() string {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is practically impossible; fall back to a
		// time-derived value rather than panicking inside a user command.
		return "000000"
	}
	return hex.EncodeToString(b)
}

// NewRunID allocates a run id that does not exist in the database yet.
func (s *Store) NewRunID(ctx context.Context) (string, error) {
	for i := 0; i < 64; i++ {
		id := RandomRunID()
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE id = ?`, id).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return id, nil
		}
	}
	return "", errors.New("could not allocate a unique run id")
}

// CreateRun inserts the initial row for a run before the child starts.
func (s *Store) CreateRun(ctx context.Context, r Run) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO runs(id, ts, cmd, cwd, label) VALUES (?,?,?,?,?)`,
		r.ID, r.TS, r.Cmd, nullString(r.Cwd), nullString(r.Label))
	return err
}

// FinishRun writes the final statistics of a run.
func (s *Store) FinishRun(ctx context.Context, id string, u RunUpdate) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE runs SET exit_code=?, duration_ms=?, raw_bytes=?, raw_lines=?, digest_bytes=?,
		 est_raw_tokens=?, digest_tokens=?, mode=?, kind=?, reducer_stats=?, label=COALESCE(NULLIF(?, ''), label)
		 WHERE id=?`,
		u.ExitCode, u.DurationMs, u.RawBytes, u.RawLines, u.DigestBytes,
		u.EstRawTokens, u.DigestTokens, u.Mode, u.Kind, u.ReducerStats, u.Label, id)
	return err
}

const runCols = `id, ts, cmd, COALESCE(cwd,''), COALESCE(label,''), COALESCE(exit_code,0),
 COALESCE(duration_ms,0), COALESCE(raw_bytes,0), COALESCE(raw_lines,0), COALESCE(digest_bytes,0),
 COALESCE(est_raw_tokens,0), COALESCE(digest_tokens,0), COALESCE(mode,''), COALESCE(kind,''), COALESCE(reducer_stats,'')`

func scanRun(sc interface{ Scan(...any) error }) (Run, error) {
	var r Run
	err := sc.Scan(&r.ID, &r.TS, &r.Cmd, &r.Cwd, &r.Label, &r.ExitCode, &r.DurationMs, &r.RawBytes,
		&r.RawLines, &r.DigestBytes, &r.EstRawTokens, &r.DigestTokens, &r.Mode, &r.Kind, &r.ReducerStats)
	return r, err
}

// GetRun loads one run by id.
func (s *Store) GetRun(ctx context.Context, id string) (Run, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id)
	r, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}

// ListRuns returns the most recent runs, newest first.
func (s *Store) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+runCols+` FROM runs ORDER BY ts DESC, id DESC LIMIT ?`, limit)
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

// AllRuns returns every run ordered oldest first (used by stats/gc).
func (s *Store) AllRuns(ctx context.Context) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runCols+` FROM runs ORDER BY ts ASC, id ASC`)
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

// SaveDigest stores the rendered digest and its facts JSON for a run.
func (s *Store) SaveDigest(ctx context.Context, runID, body, factsJSON string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO digests(run_id, body, facts) VALUES (?,?,?)
		 ON CONFLICT(run_id) DO UPDATE SET body=excluded.body, facts=excluded.facts`,
		runID, body, factsJSON)
	return err
}

// GetDigest loads the digest body for a run.
func (s *Store) GetDigest(ctx context.Context, runID string) (body string, facts string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT body, COALESCE(facts,'') FROM digests WHERE run_id = ?`, runID).Scan(&body, &facts)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return body, facts, err
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// LabelForCmd derives a short display label from a command line.
func LabelForCmd(args []string) string {
	if len(args) == 0 {
		return ""
	}
	base := args[0]
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSuffix(base, ".exe")
	if base == "" {
		return fmt.Sprintf("%s", args[0])
	}
	return base
}
