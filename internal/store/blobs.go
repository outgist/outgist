package store

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// BlobChunkSize is the uncompressed size of each stored chunk.
const BlobChunkSize = 64 * 1024

var (
	zstdOnce sync.Once
	zstdEnc  *zstd.Encoder
)

func encoder() *zstd.Encoder {
	zstdOnce.Do(func() {
		// SpeedDefault is a good balance for log-like text; EncodeAll is safe
		// for concurrent use by multiple goroutines.
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err == nil {
			zstdEnc = enc
		}
	})
	return zstdEnc
}

// WriteBlobs streams r into 64KB chunks compressed with zstd and stores them
// in the blobs table for runID. It returns the chunk count and the number of
// compressed bytes written.
func (s *Store) WriteBlobs(ctx context.Context, runID string, r io.Reader) (chunks int, stored int64, err error) {
	enc := encoder()
	if enc == nil {
		return 0, 0, fmt.Errorf("zstd encoder unavailable")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO blobs(run_id, seq, zdata) VALUES (?,?,?)`)
	if err != nil {
		return 0, 0, err
	}
	defer stmt.Close()

	if _, err = tx.ExecContext(ctx, `DELETE FROM blobs WHERE run_id = ?`, runID); err != nil {
		return 0, 0, err
	}
	buf := make([]byte, BlobChunkSize)
	seq := 0
	for {
		n, rerr := io.ReadFull(r, buf)
		if n > 0 {
			z := enc.EncodeAll(buf[:n], make([]byte, 0, 1024+n/4))
			if _, werr := stmt.ExecContext(ctx, runID, seq, z); werr != nil {
				err = werr
				return 0, 0, err
			}
			chunks++
			stored += int64(len(z))
			seq++
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			err = rerr
			return 0, 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, err
	}
	return chunks, stored, nil
}

// BlobStats reports the number of stored chunks and compressed bytes for a run.
func (s *Store) BlobStats(ctx context.Context, runID string) (chunks int, stored int64, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(LENGTH(zdata)),0) FROM blobs WHERE run_id = ?`, runID).Scan(&chunks, &stored)
	return
}

// HasBlobs reports whether original output was stored for the run.
func (s *Store) HasBlobs(ctx context.Context, runID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blobs WHERE run_id = ?`, runID).Scan(&n)
	return n > 0, err
}

// blobReader streams the decompressed concatenation of a run's chunks.
type blobReader struct {
	rows   *sql.Rows
	dec    *zstd.Decoder
	cur    []byte
	off    int
	closed bool
}

// BlobReader returns a reader over the decompressed original output of runID.
// The caller must close it. The single-connection pool means no other query
// should be executed while the reader is open; callers of recall consume it
// fully before running further queries.
func (s *Store) BlobReader(ctx context.Context, runID string) (io.ReadCloser, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT zdata FROM blobs WHERE run_id = ? ORDER BY seq ASC`, runID)
	if err != nil {
		return nil, err
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		rows.Close()
		return nil, err
	}
	return &blobReader{rows: rows, dec: dec}, nil
}

func (b *blobReader) Read(p []byte) (int, error) {
	for b.off >= len(b.cur) {
		if b.closed {
			return 0, io.EOF
		}
		if !b.rows.Next() {
			err := b.rows.Err()
			b.Close()
			if err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		var z []byte
		if err := b.rows.Scan(&z); err != nil {
			b.Close()
			return 0, err
		}
		out, err := b.dec.DecodeAll(z, nil)
		if err != nil {
			b.Close()
			return 0, fmt.Errorf("decode blob: %w", err)
		}
		b.cur = out
		b.off = 0
	}
	n := copy(p, b.cur[b.off:])
	b.off += n
	return n, nil
}

func (b *blobReader) Close() error {
	if b.closed {
		return nil
	}
	b.closed = true
	var err error
	if b.rows != nil {
		err = b.rows.Close()
	}
	if b.dec != nil {
		b.dec.Close()
	}
	return err
}

// GCResult summarises a garbage-collection pass.
type GCResult struct {
	DeletedIDs   []string `json:"deleted_ids"`
	FreedRuns    int      `json:"freed_runs"`
	FreedStored  int64    `json:"freed_stored_bytes"`
	KeptRuns     int      `json:"kept_runs"`
	RemainingSum int64    `json:"remaining_stored_bytes"`
}

type gcCandidate struct {
	ID      string
	TS      int64
	Stored  int64
	RawSize int64
}

func (s *Store) gcCandidates(ctx context.Context) ([]gcCandidate, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.ts, COALESCE((SELECT SUM(LENGTH(b.zdata)) FROM blobs b WHERE b.run_id = r.id), 0), COALESCE(r.raw_bytes, 0)
		 FROM runs r ORDER BY r.ts ASC, r.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gcCandidate
	for rows.Next() {
		var c gcCandidate
		if err := rows.Scan(&c.ID, &c.TS, &c.Stored, &c.RawSize); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GC deletes runs older than maxAge and then the oldest remaining runs until
// the total compressed blob size is at most maxStoreBytes. A zero maxAge
// disables age-based deletion; zero maxStoreBytes disables the size cap.
func (s *Store) GC(ctx context.Context, now time.Time, maxAge time.Duration, maxStoreBytes int64) (GCResult, error) {
	var res GCResult
	cands, err := s.gcCandidates(ctx)
	if err != nil {
		return res, err
	}
	cutoff := int64(0)
	if maxAge > 0 {
		cutoff = now.Add(-maxAge).UnixMilli()
	}
	var toDelete []string
	var deletedSet = map[string]bool{}
	for _, c := range cands {
		if cutoff > 0 && c.TS < cutoff {
			toDelete = append(toDelete, c.ID)
			deletedSet[c.ID] = true
		}
	}
	var remaining int64
	var kept []gcCandidate
	for _, c := range cands {
		if deletedSet[c.ID] {
			continue
		}
		remaining += c.Stored
		kept = append(kept, c)
	}
	if maxStoreBytes > 0 {
		for _, c := range kept {
			if remaining <= maxStoreBytes {
				break
			}
			toDelete = append(toDelete, c.ID)
			deletedSet[c.ID] = true
			remaining -= c.Stored
		}
	}
	for _, c := range cands {
		if deletedSet[c.ID] {
			res.FreedStored += c.Stored
		}
	}
	if len(toDelete) > 0 {
		if err := s.DeleteRuns(ctx, toDelete); err != nil {
			return res, err
		}
	}
	res.DeletedIDs = toDelete
	res.FreedRuns = len(toDelete)
	res.KeptRuns = len(cands) - len(toDelete)
	res.RemainingSum = remaining
	if res.DeletedIDs == nil {
		res.DeletedIDs = []string{}
	}
	return res, nil
}

// DeleteRuns removes runs and all associated blobs, indexed lines and digests.
func (s *Store) DeleteRuns(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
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
	for _, id := range ids {
		if _, err = tx.ExecContext(ctx, `DELETE FROM blobs WHERE run_id = ?`, id); err != nil {
			return err
		}
		if s.fts {
			if _, err = tx.ExecContext(ctx, `DELETE FROM lines_fts WHERE run_id = ?`, id); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM digests WHERE run_id = ?`, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, id); err != nil {
			return err
		}
	}
	err = tx.Commit()
	return err
}
