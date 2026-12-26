package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st, dir
}

func TestOpenSchemaAndFTS(t *testing.T) {
	st, dir := openTest(t)
	if !st.HasFTS() {
		t.Fatal("FTS5 virtual table was not created")
	}
	if _, err := os.Stat(filepath.Join(dir, "outgist.db")); err != nil {
		t.Fatalf("db file missing: %v", err)
	}
	var ver string
	if err := st.DB().QueryRow(`SELECT v FROM meta WHERE k='schema_version'`).Scan(&ver); err != nil || ver != "1" {
		t.Fatalf("schema_version = %q, err=%v", ver, err)
	}
}

func TestRunLifecycle(t *testing.T) {
	st, _ := openTest(t)
	ctx := context.Background()
	id, err := st.NewRunID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(id) != 6 {
		t.Fatalf("run id length = %d (%q)", len(id), id)
	}
	if err := st.CreateRun(ctx, Run{ID: id, TS: 1000, Cmd: "pytest -q", Cwd: "C:/work", Label: "pytest"}); err != nil {
		t.Fatal(err)
	}
	// A second NewRunID must not collide with the inserted id.
	id2, err := st.NewRunID(ctx)
	if err != nil || id2 == id {
		t.Fatalf("NewRunID collision: %q vs %q (err=%v)", id2, id, err)
	}
	if err := st.FinishRun(ctx, id, RunUpdate{
		ExitCode: 1, DurationMs: 91200, RawBytes: 2100000, RawLines: 31204, DigestBytes: 4200,
		EstRawTokens: 525000, DigestTokens: 1400, Mode: "digest", Kind: "pytest",
		ReducerStats: `{"r5_failures":12}`,
	}); err != nil {
		t.Fatal(err)
	}
	r, err := st.GetRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Cmd != "pytest -q" || r.Cwd != "C:/work" || r.Label != "pytest" || r.ExitCode != 1 || r.Mode != "digest" || r.Kind != "pytest" {
		t.Fatalf("run = %+v", r)
	}
	if r.RawBytes != 2100000 || r.DigestTokens != 1400 || r.ReducerStats == "" {
		t.Fatalf("run stats = %+v", r)
	}
	if got, want := r.Ratio(), 1-4200.0/2100000.0; got < want-1e-9 || got > want+1e-9 {
		t.Fatalf("ratio = %v, want %v", got, want)
	}
	if _, err := st.GetRun(ctx, "ffffff"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing run err = %v", err)
	}

	// ListRuns ordering and limit.
	if err := st.CreateRun(ctx, Run{ID: "aaaaaa", TS: 2000, Cmd: "go test"}); err != nil {
		t.Fatal(err)
	}
	runs, err := st.ListRuns(ctx, 10)
	if err != nil || len(runs) != 2 || runs[0].ID != "aaaaaa" {
		t.Fatalf("ListRuns = %+v (err=%v)", runs, err)
	}
	runs, _ = st.ListRuns(ctx, 1)
	if len(runs) != 1 {
		t.Fatalf("limit ignored: %d", len(runs))
	}
}

func TestDigestRoundTrip(t *testing.T) {
	st, _ := openTest(t)
	ctx := context.Background()
	if err := st.SaveDigest(ctx, "abc123", "BODY\n", `{"exit_code":1}`); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDigest(ctx, "abc123", "BODY2\n", `{"exit_code":2}`); err != nil {
		t.Fatal(err)
	}
	body, facts, err := st.GetDigest(ctx, "abc123")
	if err != nil || body != "BODY2\n" || !strings.Contains(facts, "2") {
		t.Fatalf("GetDigest = %q %q %v", body, facts, err)
	}
	if _, _, err := st.GetDigest(ctx, "nope00"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing digest err = %v", err)
	}
}

func TestBlobRoundTrip(t *testing.T) {
	st, _ := openTest(t)
	ctx := context.Background()
	// > 3 chunks, includes multibyte text and CRLF-ish data
	var b bytes.Buffer
	for i := 0; i < 5000; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", i%50))
		b.WriteString(" 中文数据 \n")
	}
	data := b.Bytes()
	chunks, stored, err := st.WriteBlobs(ctx, "b1b1b1", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	wantChunks := (len(data) + BlobChunkSize - 1) / BlobChunkSize
	if chunks != wantChunks || chunks < 2 {
		t.Fatalf("chunks = %d, want %d", chunks, wantChunks)
	}
	if stored <= 0 || stored >= int64(len(data)) {
		t.Fatalf("stored = %d, raw = %d", stored, len(data))
	}
	cnt, sum, err := st.BlobStats(ctx, "b1b1b1")
	if err != nil || cnt != chunks || sum != stored {
		t.Fatalf("BlobStats = %d %d %v", cnt, sum, err)
	}
	rc, err := st.BlobReader(ctx, "b1b1b1")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := out.ReadFrom(rc); err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("roundtrip mismatch: got %d bytes, want %d", out.Len(), len(data))
	}

	// Rewriting replaces previous blobs.
	small := []byte("only one line\n")
	chunks, _, err = st.WriteBlobs(ctx, "b1b1b1", bytes.NewReader(small))
	if err != nil || chunks != 1 {
		t.Fatalf("rewrite chunks=%d err=%v", chunks, err)
	}
	rc2, _ := st.BlobReader(ctx, "b1b1b1")
	out.Reset()
	_, _ = out.ReadFrom(rc2)
	rc2.Close()
	if out.String() != string(small) {
		t.Fatalf("after rewrite got %q", out.String())
	}

	// Empty output stores no chunks.
	if n, _, err := st.WriteBlobs(ctx, "empty1", bytes.NewReader(nil)); err != nil || n != 0 {
		t.Fatalf("empty write chunks=%d err=%v", n, err)
	}
	if has, _ := st.HasBlobs(ctx, "empty1"); has {
		t.Fatal("HasBlobs true after empty write")
	}
	if has, _ := st.HasBlobs(ctx, "b1b1b1"); !has {
		t.Fatal("HasBlobs false for stored run")
	}
}

func TestFTSIndexAndSearch(t *testing.T) {
	st, _ := openTest(t)
	ctx := context.Background()
	if !st.HasFTS() {
		t.Skip("FTS5 unavailable")
	}
	if err := st.InsertInfoLines(ctx, "run001", []InfoLine{
		{LineNo: 10, Text: "ERROR database connection refused for order 42"},
		{LineNo: 5, Text: "FAILED tests/test_order.py::test_refund - KeyError: 'refund_id'"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertInfoLines(ctx, "run002", []InfoLine{{LineNo: 1, Text: "ERROR database connection refused for order 99"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := st.SearchFTS(ctx, "run001", "KeyError", 10)
	if err != nil || len(hits) != 1 || hits[0] != 5 {
		t.Fatalf("SearchFTS KeyError = %v err=%v", hits, err)
	}
	hits, err = st.SearchFTS(ctx, "run001", "database connection", 10)
	if err != nil || len(hits) != 1 || hits[0] != 10 {
		t.Fatalf("SearchFTS phrase = %v err=%v", hits, err)
	}
	// run filter must isolate runs.
	hits, _ = st.SearchFTS(ctx, "run002", "database", 10)
	if len(hits) != 1 || hits[0] != 1 {
		t.Fatalf("run filter failed: %v", hits)
	}
	hits, err = st.SearchFTS(ctx, "run001", "nonexistentterm", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("unexpected hits %v err=%v", hits, err)
	}
	// A syntactically odd query must not corrupt anything (may return error or 0).
	_, _ = st.SearchFTS(ctx, "run001", `"`, 10)
	n, _ := st.IndexedLineCount(ctx, "run001")
	if n != 2 {
		t.Fatalf("IndexedLineCount = %d, want 2", n)
	}
}

func TestDeleteAndGC(t *testing.T) {
	st, _ := openTest(t)
	ctx := context.Background()
	now := time.Now()
	mk := func(id string, ageDays int, size int) {
		ts := now.Add(-time.Duration(ageDays) * 24 * time.Hour).UnixMilli()
		if err := st.CreateRun(ctx, Run{ID: id, TS: ts, Cmd: "cmd-" + id}); err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte("abcdefghij"), size/10+1)
		if _, _, err := st.WriteBlobs(ctx, id, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveDigest(ctx, id, "DIGEST "+id, "{}"); err != nil {
			t.Fatal(err)
		}
		if st.HasFTS() {
			if err := st.InsertInfoLines(ctx, id, []InfoLine{{LineNo: 1, Text: "ERROR unique_" + id}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.FinishRun(ctx, id, RunUpdate{ExitCode: 1, Mode: "digest", Kind: "text", RawBytes: int64(len(data)), RawLines: int64(size/10 + 1), DigestBytes: int64(len("DIGEST " + id)), EstRawTokens: 100, DigestTokens: 3}); err != nil {
			t.Fatal(err)
		}
	}
	mk("old001", 20, 100000) // older than 14 days
	mk("mid002", 10, 100000)
	mk("new003", 1, 100000)
	mk("new004", 0, 100000)

	// Age-based GC: only old001 goes.
	res, err := st.GC(ctx, now, 14*24*time.Hour, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if res.FreedRuns != 1 || len(res.DeletedIDs) != 1 || res.DeletedIDs[0] != "old001" || res.KeptRuns != 3 {
		t.Fatalf("age GC = %+v", res)
	}
	if _, err := st.GetRun(ctx, "old001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old001 still present: %v", err)
	}
	if _, _, err := st.GetDigest(ctx, "old001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old001 digest still present: %v", err)
	}
	if has, _ := st.HasBlobs(ctx, "old001"); has {
		t.Fatal("old001 blobs still present")
	}
	if st.HasFTS() {
		if hits, _ := st.SearchFTS(ctx, "old001", "unique", 10); len(hits) != 0 {
			t.Fatalf("old001 FTS rows still present: %v", hits)
		}
	}

	// Size-cap GC: remaining total is 3 * ~110KB stored; cap below that removes oldest first (mid002).
	_, totalNow, _ := st.BlobStats(ctx, "mid002")
	_, total3, _ := st.BlobStats(ctx, "new003")
	_, total4, _ := st.BlobStats(ctx, "new004")
	capBytes := total3 + total4 + totalNow/2 // mid002 alone won't fit
	res, err = st.GC(ctx, now, 0, capBytes)
	if err != nil {
		t.Fatal(err)
	}
	if res.FreedRuns < 1 || res.DeletedIDs[0] != "mid002" {
		t.Fatalf("size GC = %+v", res)
	}
	if res.RemainingSum > capBytes {
		t.Fatalf("remaining %d > cap %d", res.RemainingSum, capBytes)
	}
	if _, err := st.GetRun(ctx, "new004"); err != nil {
		t.Fatalf("newest run should survive: %v", err)
	}

	// Second GC with the same constraints removes nothing.
	res2, err := st.GC(ctx, now, 14*24*time.Hour, 100<<20)
	if err != nil || res2.FreedRuns != 0 {
		t.Fatalf("second GC = %+v err=%v", res2, err)
	}

	all, err := st.AllRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if r.TS > now.UnixMilli() {
			t.Fatalf("future run? %+v", r)
		}
	}
}
