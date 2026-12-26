package store

import (
	"context"
	"fmt"
	"strings"
)

// InfoLine is one indexed "information line" with its 1-based line number.
type InfoLine struct {
	LineNo int
	Text   string
}

// InsertInfoLines adds information lines to the FTS5 index for a run. It is a
// no-op when FTS5 is unavailable or lines is empty.
func (s *Store) InsertInfoLines(ctx context.Context, runID string, lines []InfoLine) error {
	if !s.fts || len(lines) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO lines_fts(text, run_id, line_no) VALUES (?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, l := range lines {
		if _, err = stmt.ExecContext(ctx, truncateRunes(l.Text, 500), runID, l.LineNo); err != nil {
			return err
		}
	}
	err = tx.Commit()
	return err
}

// SearchFTS returns indexed line numbers for runID whose text matches term,
// in ascending line order. It returns nil (and no error) when FTS5 is off.
func (s *Store) SearchFTS(ctx context.Context, runID, term string, limit int) ([]int, error) {
	if !s.fts {
		return nil, nil
	}
	term = strings.TrimSpace(term)
	if term == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 500
	}
	// Quote as an FTS5 phrase; embedded double quotes are escaped by doubling.
	q := `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
	rows, err := s.db.QueryContext(ctx,
		`SELECT line_no FROM lines_fts WHERE lines_fts MATCH ? AND run_id = ? ORDER BY line_no ASC LIMIT ?`,
		q, runID, limit)
	if err != nil {
		return nil, fmt.Errorf("fts query: %w", err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// IndexedLineCount counts indexed lines for a run (used by doctor/show).
func (s *Store) IndexedLineCount(ctx context.Context, runID string) (int, error) {
	if !s.fts {
		return 0, nil
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM lines_fts WHERE run_id = ?`, runID).Scan(&n)
	return n, err
}

func truncateRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}
