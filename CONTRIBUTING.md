# Contributing to outgist

Thanks for taking a look! This is a small Go project with a strong bias toward
determinism, offline operation and an honest benchmark.

## Development

Requirements: Go 1.26+ (see `go.mod`). No cgo, no external services.

```bash
go test ./...
go vet ./...
go run ./bench -check bench/baseline.json        # 20-case regression gate (~10 s)
go run ./bench -bin ./bin/outgist -md bench/report.md -json bench/results.json   # full 300 cases
```

`make build`, `make test`, `make bench`, `make bench-smoke`, `make baseline`.

## Ground rules

- **Determinism**: digest output must be byte-identical for identical inputs.
  Do not introduce randomness, map iteration into rendered output, wall-clock
  values or goroutine races into the reducer/render path.
- **Never lose facts**: every new reducer or render change must keep
  `digest.Verify` green. Add a case to `internal/digest/digest_test.go` and,
  when it reflects a new output shape, a generator variant in `bench/corpus.go`.
- **Never fail the wrapped command**: errors inside outgist (store, FTS, digest,
  panics, timeouts) must degrade to pass-through/fallback output and preserve
  the child's exit code.
- **Original output stays intact on disk**: redaction (R2) is digest-only.
- **No network in the default path**: any new outbound call must be opt-in and
  documented.
- **No secrets in tests**: use obviously fake tokens (e.g. `sk-1234...`).

## Bench changes

If you change compression or recall behaviour, re-run the full benchmark and
regenerate the baseline only when the change is intentional:

```bash
go run ./bench -bin ./bin/outgist -md bench/report.md -json bench/results.json
go run ./bench -cases 20 -baseline bench/baseline.json
```

Explain any regression in the PR description instead of silently lowering the
baseline.

## Windows notes

Line endings in the repo are LF. Paths inside digests are normalised to `/`.
GBK handling lives in `internal/encoding` and is covered by `engine_test.go`
(`HELPER_MODE=gbk`).

## Reporting bugs

Please include: OS, `outgist --version`, `outgist doctor` output, the wrapped command
(or a minimal fixture producing the same output shape), and whether the
problem is in the digest, `recall`, the MCP server or the store.
