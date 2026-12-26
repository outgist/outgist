# sqz benchmark report

Generated: 2026-12-26T13:35:45+08:00 · cases: 300 · digest budget: 1500 tokens · platform: windows/amd64 · Go: go1.27.5

## Overall

| metric | value |
|---|---|
| cases | 300 |
| total raw bytes | 12.4 MB |
| total digest bytes | 437.5 KB |
| median byte cut | 94.0% |
| mean byte cut | 92.2% (range 49.8% – 99.9%) |
| digest tokens p50 / p95 / max | 329 / 634 / 860 |
| input tokens p50 | 6,045 |
| contract facts coverage | 100.0% (2114 / 2114) |
| recall hit@1 / hit@3 | 100.0% / 100.0% (587 / 587) |
| exit code fidelity | 100.0% (300 / 300) |
| end-to-end latency p50 / p95 | 163.4 ms / 193.7 ms |
| sqz overhead p50 / p95 | 17.0 ms / 42.1 ms (p95 63.3% of child time) |
| non-digest modes | 0 |
| errors | 0 |

## By category

| category | cases | median cut | facts | hit@1 | hit@3 | tokens p50 | tokens p95 | latency p50 | latency p95 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| pytest | 60 | 95.9% | 100.0% | 100.0% | 100.0% | 321 | 661 | 171.3 ms | 191.9 ms |
| jest | 50 | 94.8% | 100.0% | 100.0% | 100.0% | 250 | 363 | 159.1 ms | 170.3 ms |
| go | 20 | 95.3% | 100.0% | 100.0% | 100.0% | 172 | 244 | 158.5 ms | 169.5 ms |
| rust | 20 | 81.1% | 100.0% | 100.0% | 100.0% | 247 | 596 | 154.3 ms | 164.2 ms |
| stack | 50 | 88.4% | 100.0% | 100.0% | 100.0% | 532 | 857 | 156.6 ms | 167.0 ms |
| diff | 20 | 91.1% | 100.0% | 100.0% | 100.0% | 453 | 512 | 157.6 ms | 164.3 ms |
| json | 20 | 99.4% | 100.0% | 100.0% | 100.0% | 182 | 182 | 174.1 ms | 205.2 ms |
| kubectl | 20 | 88.1% | 100.0% | 100.0% | 100.0% | 631 | 634 | 167.1 ms | 176.8 ms |
| chinese | 40 | 98.3% | 100.0% | 100.0% | 100.0% | 409 | 410 | 175.8 ms | 199.2 ms |

## Method

- Every case is generated deterministically by `bench/corpus.go` (synthetic but shaped after real pytest, jest, go test, cargo, rustc, Python/Java/Node stacks, git diffs, JSON API responses, kubectl describe and Chinese/GBK logs).
- Each case is executed end to end: `sqz run --budget N --json -- sqz __replay --exit <code> <fixture>`; the digest is then checked against per-case required-fact regexes, and every recall question is answered through `sqz recall <id> --grep ... --json`.
- `cut = 1 - digest_bytes / raw_bytes` where raw bytes are the child's original output bytes (GBK bytes for GBK cases) and digest bytes are UTF-8.
- `hit@1` requires the expected line to be the first returned match; `hit@3` allows it to be among the first three matches.
- `overhead = wall_ms (measured inside sqz around the run) - child duration`; it covers ingest, zstd compression, SQLite writes, reducer pipeline, digest rendering and FTS indexing. `end-to-end latency` additionally includes OS process creation of the sqz binary and is dominated by process startup when the wrapped command is short.
- Token counts use the built-in heuristic (`±15%`). Memory (RSS) is not measured by this harness.
