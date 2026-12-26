# outgist benchmark report

Generated: 2026-12-26T14:21:54+08:00 · cases: 300 · digest budget: 1500 tokens · platform: windows/amd64 · Go: go1.27.5

## Overall

| metric | value |
|---|---|
| cases | 300 |
| total raw bytes | 12.4 MB |
| total digest bytes | 441.0 KB |
| median byte cut | 93.9% |
| mean byte cut | 92.2% (range 49.5% – 99.9%) |
| digest tokens p50 / p95 / max | 331 / 638 / 863 |
| input tokens p50 | 6,045 |
| contract facts coverage | 100.0% (2114 / 2114) |
| recall hit@1 / hit@3 | 100.0% / 100.0% (587 / 587) |
| exit code fidelity | 100.0% (300 / 300) |
| end-to-end latency p50 / p95 | 168.5 ms / 196.3 ms |
| outgist overhead p50 / p95 | 18.0 ms / 44.0 ms (p95 63.7% of child time) |
| non-digest modes | 0 |
| errors | 0 |

## By category

| category | cases | median cut | facts | hit@1 | hit@3 | tokens p50 | tokens p95 | latency p50 | latency p95 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| pytest | 60 | 95.8% | 100.0% | 100.0% | 100.0% | 324 | 664 | 177.2 ms | 197.7 ms |
| jest | 50 | 94.7% | 100.0% | 100.0% | 100.0% | 253 | 366 | 165.2 ms | 183.1 ms |
| go | 20 | 95.2% | 100.0% | 100.0% | 100.0% | 175 | 247 | 162.8 ms | 180.4 ms |
| rust | 20 | 80.8% | 100.0% | 100.0% | 100.0% | 250 | 600 | 159.7 ms | 180.1 ms |
| stack | 50 | 88.3% | 100.0% | 100.0% | 100.0% | 536 | 860 | 164.0 ms | 179.9 ms |
| diff | 20 | 91.1% | 100.0% | 100.0% | 100.0% | 455 | 515 | 163.5 ms | 182.6 ms |
| json | 20 | 99.4% | 100.0% | 100.0% | 100.0% | 184 | 184 | 182.0 ms | 217.3 ms |
| kubectl | 20 | 88.0% | 100.0% | 100.0% | 100.0% | 635 | 638 | 170.3 ms | 175.1 ms |
| chinese | 40 | 98.3% | 100.0% | 100.0% | 100.0% | 412 | 413 | 181.8 ms | 196.0 ms |

## Method

- Every case is generated deterministically by `bench/corpus.go` (synthetic but shaped after real pytest, jest, go test, cargo, rustc, Python/Java/Node stacks, git diffs, JSON API responses, kubectl describe and Chinese/GBK logs).
- Each case is executed end to end: `outgist run --budget N --json -- outgist __replay --exit <code> <fixture>`; the digest is then checked against per-case required-fact regexes, and every recall question is answered through `outgist recall <id> --grep ... --json`.
- `cut = 1 - digest_bytes / raw_bytes` where raw bytes are the child's original output bytes (GBK bytes for GBK cases) and digest bytes are UTF-8.
- `hit@1` requires the expected line to be the first returned match; `hit@3` allows it to be among the first three matches.
- `overhead = wall_ms (measured inside outgist around the run) - child duration`; it covers ingest, zstd compression, SQLite writes, reducer pipeline, digest rendering and FTS indexing. `end-to-end latency` additionally includes OS process creation of the outgist binary and is dominated by process startup when the wrapped command is short.
- Token counts use the built-in heuristic (`±15%`). Memory (RSS) is not measured by this harness.
