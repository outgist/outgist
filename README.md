# outgist — 给编码 Agent 用的上下文压缩代理

[![CI](https://github.com/outgist/outgist/actions/workflows/ci.yml/badge.svg)](https://github.com/outgist/outgist/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
![version](https://img.shields.io/badge/version-v0.1.0-blue)

> **命令照常跑，Agent 只看到一份不超过 1500 token、保留全部关键事实的摘要；原文留在本地，一行 `recall` 取回任意片段。**

`outgist` 是一个单二进制、零外网请求、纯 Go 的命令行工具和 MCP 服务器：它包住 `pytest` / `jest` / `go test` / `cargo` / `git diff` / `kubectl describe` 这类"话多"的命令，把 stdout + stderr 流式收下来，原文用 zstd 压缩存进本地 SQLite，然后输出一份确定性（不调 LLM）的结构化摘要——退出码、首条错误、失败用例的 `文件:行号`、汇总统计、原始字节数/行数、`run_id` 与召回提示一个都不少。

```
原始 2.1 MB / 31,204 行  →  摘要 4.2 KB / ~1,400 tokens  →  原文 100% 留在本地
```

- **不改工作方式**：`outgist run -- pytest -q`，或者作为 MCP 服务器给 Claude Code / Codex / 任意 MCP 客户端调用。
- **摘要可复现**：纯确定性规则管线（归一化/脱敏/栈折叠/去重计数/测试解析/JSON 骨架/编译诊断/diff 摘要），同输入字节级一致。
- **不丢信息**：原文 zstd 分块（64 KB）存 SQLite；`outgist recall <id> --grep / --lines` 按需取回，FTS5 索引信息行 + 全量流式扫描兜底。
- **Windows 友好**：GBK/UTF-8 自动识别、CRLF、`\r` 进度条覆盖行、ANSI 转义序列全部处理；退出码与信号原样透传。

---

## 真实输出

对 `testdata/pytest_sample.txt`（965 行 / 54.4 KB 的 pytest 输出，含 12 个失败、876 行重复 warning）执行：

```console
$ outgist run --label pytest -- ./bin/outgist.exe __replay --exit 1 testdata/pytest_sample.txt
[outgist 429c3b] ./bin/outgist.exe __replay --exit 1 testdata/pytest_sample.txt   exit 1   54.4 KB / 965 lines -> 1.8 KB  (~96.6% cut, ~13.4k tokens saved)   66ms
summary  12 failed, 340 passed, 8 warnings in 91.20s
first_error  E AssertionError: expected 401, got 200
failures (12 total; 1-12 of 12, format: file:line · test · message)
   1. tests/test_auth.py:45      test_login_expired     AssertionError: expected 401, got 200
   2. tests/test_order.py:112    test_refund_partial    KeyError: 'refund_id'
   3. tests/test_parser.py:18    test_parse_empty       ValueError: empty payload
   4. tests/test_extra_0.py:20   test_extra_0           AssertionError: extra failure 0
   ...
  12. tests/test_extra_8.py:28   test_extra_8           AssertionError: extra failure 8
duplicates (876 repeated lines folded; top shown)
  ×180    C:/work/demo/pkg/legacy.py:12: DeprecationWarning: datetime.utcnow() is deprecated, ...
  ×340  tests/test_misc.py::test_case_000 PASSED [   0%]
omitted  947 lines · 876 duplicate lines folded · 0 stack frames · 0 items not shown
full     outgist recall 429c3b --grep "test_login_expired"   |   outgist recall 429c3b --lines 880-920
```

条数超预算时会自动截断并给出继续取回的提示；`--grep` 可以从压缩原文里精确取回（FTS5 索引信息行，未命中回退全量扫描）：

```console
$ outgist recall 429c3b --grep "expected 401" -C 2
[outgist recall @ lines 888-892, 951-955]  grep "expected 401" · 2 matches · run 429c3b
888 |         resp = client.get('/x')
889 | >       assert resp.status_code == 401
890 | E       AssertionError: expected 401, got 200
891 |
892 | tests/test_auth.py:45: AssertionError
951 | tests/test_extra_8.py:28: AssertionError
952 | =========================== short test summary info ===========================
953 | FAILED tests/test_auth.py::test_login_expired - AssertionError: expected 401, got 200
...
```

> 上面两段都是本仓库当前二进制跑出来的原始输出（`429c3b` 是当时的 run id）。pytest 样例是合成的，用来在没有安装 pytest 的环境里做可复现演示。

---

## 基准结果（300 例，可复现）

`bench/` 用确定性生成器构造 300 个 fixture（9 类），每一个都**端到端跑真实二进制**（`outgist run` + 每个问题一次 `outgist recall`），并逐条校验 `required_facts` 正则与召回命中：

| 指标 | 实测（300 例，budget=1500） | 设计验收线 |
|---|---|---|
| 字节压缩率（中位数） | **94.0%**（均值 92.2%，范围 49.8%–99.9%） | ≥ 90% |
| 摘要 token 中位数 / p95 / 最大 | **329 / 634 / 860** | 中位 ≤1500，p95 ≤1650 |
| 8 项契约必留事实覆盖率 | **100.0%**（2114 / 2114 条正则） | ≥ 98% |
| recall hit@1 / hit@3 | **100.0% / 100.0%**（587 / 587 问） | hit@3 ≥ 95% |
| 退出码一致 | **300 / 300** | 100% |
| 端到端时延 p50 / p95（含进程启动） | 163 ms / 194 ms | — |
| outgist 内部处理开销 p50 / p95 | **17 ms / 42 ms** | p95 ≤ 40 ms |

按类别（中位压缩率 / 事实覆盖 / hit@3 / 摘要 token p95）：

| 类别 | 例数 | 中位压缩率 | 事实覆盖 | hit@3 | token p95 |
|---|---:|---:|---:|---:|---:|
| pytest | 60 | 95.9% | 100% | 100% | 661 |
| jest | 50 | 94.8% | 100% | 100% | 363 |
| go test | 20 | 95.3% | 100% | 100% | 244 |
| rust（cargo test + rustc 诊断） | 20 | 81.1% | 100% | 100% | 596 |
| stack（Python/Java/Node） | 50 | 88.4% | 100% | 100% | 857 |
| diff | 20 | 91.1% | 100% | 100% | 512 |
| JSON | 20 | 99.4% | 100% | 100% | 182 |
| kubectl describe | 20 | 88.1% | 100% | 100% | 634 |
| 中文日志 + GBK | 40 | 98.3% | 100% | 100% | 410 |

完整报告见 [bench/report.md](bench/report.md) 与 [docs/BENCHMARK.md](docs/BENCHMARK.md)。**这些数字来自合成语料**（形状模仿真实输出），不是 300 个真实仓库；它证明管线与契约成立，但不能替代真实世界评测。语料与题目在 `bench/corpus.go` 中完全公开，`make bench` 可一键复现。

大输出实测（Windows 本机，`--budget 1500`）：

| 输入 | 结果 | 备注 |
|---|---|---|
| 10 MB 中文日志（116k 行） | `digest`，输出 1.4 KB，`wall_ms` 591 ms（子进程 117 ms） | 3 秒上限内完成 |
| 80 MB 中文日志（971k 行） | 触发 3 秒上限 → `passthrough` 兜底（首尾 256 KB 环形缓冲，524 KB 输出） | 处理吞吐约 21 MB/s，未达到设计里"1 GB < 3 秒"的预期 |

---

## 安装

**本地构建（当前推荐，仓库尚未发布 release）：**

```bash
git clone <your-fork-or-this-repo> outgist && cd outgist
go build -o bin/outgist ./cmd/outgist        # Windows 得到 bin/outgist.exe
./bin/outgist --version
```

需要 Go **1.26+**（`modernc.org/sqlite` 与 `golang.org/x/text` 当前版本的要求；设计文档原写 Go 1.24，见差异说明）。

发布后可用（仓库地址 `outgist/outgist`，推送仓库并打标签后生效，见 [docs/RELEASE.md](docs/RELEASE.md)）：

```bash
go install github.com/outgist/outgist/cmd/outgist@latest
curl -fsSL https://raw.githubusercontent.com/outgist/outgist/main/install.sh | sh   # Linux / macOS
irm https://raw.githubusercontent.com/outgist/outgist/main/install.ps1 | iex          # Windows
```

## 快速开始

```bash
# 1) 包装一条命令（注意 -- 之后的全部参数原样交给子进程）
outgist run -- pytest -q
outgist run --budget 800 --label diff -- git diff
outgist run --timeout 600 -- npm test

# 2) 看最近跑过什么
outgist list
outgist show 429c3b

# 3) 从原文里精确取回
outgist recall 429c3b --grep "KeyError" -C 3
outgist recall 429c3b --lines 12000-12060
outgist recall 429c3b --grep "refund" --max-bytes 4000 --json   # 截断时会返回 next_after_line

# 4) 省了多少
outgist stats --since 7d
outgist stats --md

# 5) 清理与自检
outgist gc --older-than 14d
outgist doctor
```

退出码约定：`outgist run` 的退出码 = 子进程退出码；超时返回 `124`；被信号终止按 `128+N` 返回（数据库里记 `-N`）。`--raw` 完全透传 stdio、不捕获不落盘，留给 vim / less / REPL 等交互程序。

### 命令一览

| 命令 | 说明 |
|---|---|
| `outgist run [--budget N] [--label L] [--raw] [--no-store] [--timeout S] [--llm] [--json] -- <cmd...>` | 运行并压缩输出；小输出（< 预算一半）直接透传；`--raw` 不捕获 |
| `outgist recall <id> [--grep P] [--regex] [--lines A-B] [-C N] [--after-line N] [--max-bytes N] [--json]` | 看摘要 / grep 上下文 / 精确行号，支持翻页 |
| `outgist list [-n 20]` | 最近运行（ID / 时间 / 退出码 / 类型 / 压缩率） |
| `outgist show <id>` | 摘要 + 原文统计 + reducer 命中计数 |
| `outgist stats [--since 7d] [--md]` | 累计节省、压缩率中位数、token p50/p95，可出 markdown 表 |
| `outgist mcp` | stdio MCP 服务器（`run` / `recall` / `list_runs`） |
| `outgist hook install <shell\|bash\|zsh\|powershell\|claude-code\|codex>` | 打印接入片段（只打印，不修改任何文件） |
| `outgist gc [--older-than 14d] [--max-store-mb 500]` | 按天数与容量上限清理 run |
| `outgist doctor` | 自检：数据目录、FTS5 往返、zstd、GBK 解码、ANSI/CR |

环境变量：`OUTGIST_HOME` 覆盖数据目录（默认 Windows `%LOCALAPPDATA%\outgist`、macOS `~/Library/Application Support/outgist`、Linux `~/.local/share/outgist`）；`OUTGIST_COMPRESS_TIMEOUT_MS` 调试用，覆盖摘要阶段的 3 秒上限。

## 接入编码 Agent（MCP）

```bash
# Claude Code
claude mcp add outgist -- outgist mcp
```

或写入任意 MCP 客户端的配置：

```json
{
  "mcpServers": {
    "outgist": { "command": "outgist", "args": ["mcp"] }
  }
}
```

Codex CLI（`~/.codex/config.toml`）：

```toml
[mcp_servers.outgist]
command = "outgist"
args = ["mcp"]
```

MCP 暴露 3 个工具：

| 工具 | 入参 | 返回 |
|---|---|---|
| `run` | `command`, `timeout_sec?`, `budget_tokens?`, `raw?` | 文本 = 摘要；结构化 = `{id, exit_code, digest, bytes_in, bytes_out, truncated, ...}`。非零退出码写在摘要里，**不是**工具错误 |
| `recall` | `id`, `grep?`, `regex?`, `start_line?`, `end_line?`, `context?`, `max_bytes?`, `after_line?` | 文本 = 带行号的片段；结构化 = `{id, mode, lines, text, truncated, matches, next_after_line?}` |
| `list_runs` | `limit?` | 最近运行列表（含 id 与压缩率） |

工具描述里直接写了 **“Do NOT re-run a failing command to see more output; call recall with the id first.”**——用工具描述引导模型行为。`run` 通过 `cmd /C`（Windows）或 `sh -c` 执行命令行。

> 说明：MCP 服务器**同步**处理请求（一次 `run` 执行期间不响应其他请求），stdout 只输出协议消息。当前实现基于换行分隔的 JSON-RPC 2.0，已用自带的客户端测试覆盖 `initialize` / `tools/list` / `tools/call` / 通知 / 错误码，但**没有在 Claude Code 等真实客户端里联调过**。

---

## 工作原理

```
调用方:  outgist run -- <cmd>                         MCP 客户端 (stdio JSON-RPC)
              │                                         │
              ▼                                         ▼
        runner：两路管道按行归并（stderr 行加 "[stderr] " 前缀），信号/超时/退出码透传
              │
              ▼
        ingest：spool 临时文件（UTF-8，GBK 自动转码）+ 首尾 256KB 环形缓冲 + O(1) 统计
              │
     ┌────────┴─────────── 子进程退出后 ───────────────────────────┐
     ▼                                                             ▼
  WriteBlobs: 64KB 分块 → zstd → SQLite blobs           pass 2（3 秒上限，panic 兜底）:
                                                          Reducer 管线 R1–R8（单遍流式）
                                                          + FTS5 只索引"信息行"
                                                             │
                                                             ▼
                                                   Budgeter + Render → 摘要
                                                             │
                                                             ▼
                                          runs / digests / lines_fts 落库 → 输出摘要
                                                             ▲
                               outgist recall <id> ── FTS5 候选（验证）→ 未命中则全量流式扫描
```

**8 个确定性 Reducer**（`internal/reducer/`）：

| 编号 | 作用 | 要点 |
|---|---|---|
| R1 归一化 | 去 ANSI、`\r` 覆盖动画只留终态、控制字符、单行 ≤2000 字符 | 幂等 |
| R2 脱敏 | 只在**摘要**里替换 `sk-*` / `ghp_*` / `AKIA*` / `password=` / `Bearer` / URL 凭据 | 原文保留；幂等 |
| R3 栈折叠 | Python / Java / Node / Go / Rust 帧；每块保留顶部 3 + 底部 8 + 工作区内帧，其余折叠 | 相同栈块合并计数（`×N`） |
| R4 去重计数 | 数字 / 时间戳 / UUID / hex / 进度百分比归一后合并，保留首次出现与次数 | 手写扫描器，无正则热路径 |
| R5 测试汇总 | pytest / jest / go test / cargo test 的汇总行 + 失败清单（`文件:行号 · 测试 · 消息`） | 最多 200 条，摘要展示 ≤25 条 |
| R6 JSON 骨架 | 深度 ≤3，数组给长度 + 首元素字段名，超长字符串截 200 字符 | >4MB 退化为顶层键 |
| R7 编译诊断 | rustc / tsc / gcc / go vet，按文件分组，保留错误码与首行 | 代码片段行不会污染去重 |
| R8 diff 摘要 | 文件清单 + 每文件 `+n/-m`；改动最多的 3 个文件保留 hunk 头 | 上限 40 个文件 |

**8 项契约事实**（`digest.Verify` 逐项检查，渲染后用修复行兜底）：退出码、首条错误、`文件:行号`、汇总行、命令与耗时、原始字节/行数、`run_id` + 召回提示、省略标记。预算 300–8000 tokens（默认 1500），头部与 `omitted/full` 页脚永不被裁。

所有细节（数据模型、ADR、与设计文档的差异、已知缺口）在 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。

## 隐私与安全

- **默认零网络请求**：只有显式 `--llm` 且配置 `llm.enabled = true` 时才会调用你配置的 OpenAI 兼容接口；代码里 `net/http` 只出现在 `internal/llm`。
- **数据只在本地**：`~/.outgist`（或 `%LOCALAPPDATA%\outgist` / `$OUTGIST_HOME`）下的 `outgist.db`；目录 0700、数据库 0600（Windows 上权限位不生效，由用户目录 ACL 保护）。
- **摘要会进入 Agent 上下文**（可能被发往模型服务商）：R2 只覆盖常见密钥形状（`sk-*`、`ghp_*`、`AKIA*`、`password=`、`token=`、`api_key=`、`Bearer`、`Basic`、URL 内凭据）。**不要把生产密钥打进日志**；不确定时用 `--no-store`（只留摘要不留原文）或 `--raw`。
- **原文不脱敏**：`recall` 返回的是本地原始输出（含密钥）。`--no-store` 时不保存原文，`recall` 只能看摘要。
- 摘要里的数字/ID 都来自原文；`outgist` 不包含任何分析 SDK、遥测或自动更新。

## 已知限制与与设计的差距（v0.1.0）

| 项目 | 设计目标 | 实际 | 说明 |
|---|---|---|---|
| 1 GB 日志两遍流式处理 | < 3 秒 | 约 21 MB/s；80 MB 即触达 3 秒上限并**降级为首尾环形缓冲透传** | 3 秒降级机制按设计工作，但吞吐远未达标；大输出会失去摘要。见 ARCHITECTURE 的"性能瓶颈与优化方向" |
| 常驻内存 | ≤ 25 MB | 80 MB 输入实测峰值 **33.7 MB**（Windows 工作集） | 超出 8.7 MB；主要来自 Go 运行时 + SQLite 页缓存 + 环形缓冲（固定 512 KB）+ 每行读取缓冲 |
| 额外开销 p95 | ≤ 40 ms 且 ≤ 1.5% | 内部开销 p50 **17 ms** / p95 **42.1 ms**；短子进程下占比远高于 1.5% | 与 40 ms 目标基本持平；占比目标只在子进程耗时 > 数秒时才成立 |
| Cargo 依赖 | Go 1.24 | Go **1.26** | `modernc.org/sqlite`、`x/text` 当前版本要求 |
| `--exact-token`、`--json-path`、`--stdin` | P1/可选 | 未实现 | 仅启发式 token 估算（±15%）；JSON 只做全量骨架 |
| `--llm` 润色 | 可选，事实校验失败回退 | 已实现并通过编译与"缺事实即丢弃"的单元测试路径 | **未对真实 LLM 端点做过联调**（本机无密钥/网络条件），视为实验性 |
| 真实客户端联调 | Claude Code / Codex | MCP 协议有自动化测试，但**未在真实客户端**验证 | 发布前需手工验证 |
| 语料真实性 | — | 300 例均为合成 fixture | 没有跑真实 OSS 仓库的 pytest/vitest/go test；不能把这些数字当作真实世界保证 |
| 任务成功率 A/B | 非劣 | **未测** | 需要真实模型与真实 bug 任务，超出本地离线范围 |
| 二进制体积 | ~12 MB 估计 | **19 MB**（默认构建）/ **13 MB**（`-s -w` strip 后，windows/amd64） | `modernc.org/sqlite` 较大 |
| `hook install` | 打印或写入 | 只打印（不写任何文件） | 遵循"不擅自改用户配置" |
| 交互式 TTY 程序 | v0.1 不代理 | 不检测 TTY 程序，只提供 `--raw` | 对 vim/less 等需手动加 `--raw` |

其他实现层面的取舍见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。

## 开发

```bash
go test ./...                         # 单元 / 集成测试（含 GBK、超时、MCP 协议、recall 翻页）
go vet ./...
go run ./bench -cases 20 -check bench/baseline.json    # 基准门禁：压缩率/事实覆盖/召回下降 >2pp 即失败
go run ./bench -bin ./bin/outgist -md bench/report.md -json bench/results.json   # 全量 300 例
go run ./bench -write-cases bench/cases.jsonl          # 只导出 300 条用例标注
```

`make` 目标：`build` / `test` / `bench` / `bench-smoke` / `baseline` / `cross` / `clean`。

目录结构：

```
cmd/outgist/               入口（含可选 CPU profile：OUTGIST_CPUPROFILE）
internal/cli/          cobra 子命令
internal/engine/       一次 run 的编排（spool → blobs → reducer → digest → store）
internal/runner/       supervisor：两路管道、信号、超时、退出码（unix/windows 分文件）
internal/ingest/       行归并、spool、环形缓冲、GBK 解码
internal/encoding/     UTF-8/GBK、ANSI、CR 覆盖、规范化
internal/reducer/      R1–R8 + Pipeline（单遍、O(1) 内存）
internal/classify/     kind 识别（pytest/jest/gotest/cargo/stack/diff/json/log/text）
internal/digest/       预算分配、渲染、8 项事实校验
internal/store/        SQLite schema、runs、zstd blobs、FTS5、gc
internal/recall/       摘要 / 行区间 / grep（FTS 候选 + 全量扫描）与翻页
internal/mcp/          换行 JSON-RPC 2.0 stdio 服务器
internal/stats/        聚合与 markdown 报告
internal/llm/          可选润色（OpenAI 兼容，BYOK）
bench/                 语料生成器、评测驱动、结果与基线、CI 门禁
testdata/              测试与演示用的黄金样例
docs/                  ARCHITECTURE / BENCHMARK / RELEASE
```

## 文档

- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — 架构、数据流、模块、ADR、与设计的差异、性能瓶颈分析
- [docs/BENCHMARK.md](docs/BENCHMARK.md) — 语料构成、方法、完整结果、复现步骤、局限
- [docs/RELEASE.md](docs/RELEASE.md) — 发布前检查清单（**当前尚未执行发布**）
- [bench/report.md](bench/report.md) — 最近一次 300 例原始报告
- [CHANGELOG.md](CHANGELOG.md) — v0.1.0 变更
- [README.en.md](README.en.md) — English README

## License

[MIT](LICENSE)
