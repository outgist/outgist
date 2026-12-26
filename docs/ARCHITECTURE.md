# outgist 架构说明（v0.1.0 实现版）

> 对应设计文档《outgist — 项目架构与实施方案 v1.0》。本文记录**实际实现**的结构、流程、关键决策，以及实现与设计稿不一致的地方。

## 1. 包结构与对应关系

| 设计稿目录 | 实现 | 说明 |
|---|---|---|
| `cmd/outgist/main.go` | `cmd/outgist/main.go` | 入口；支持 `OUTGIST_CPUPROFILE` 生成 CPU profile |
| `internal/cli` | `internal/cli` | cobra 子命令：run / recall / list / show / stats / mcp / hook / gc / doctor + 隐藏的 `__replay`（benchmark 夹具回放） |
| `internal/runner` | `internal/runner` | 子进程监管：`runner.go` + `proc_unix.go` / `proc_windows.go`（build tag 分平台） |
| `internal/ingest` | `internal/ingest` | 64KB 缓冲读行、spool 文件、stderr 归并打标、首尾 256KB 环形缓冲、token 估算累计 |
| `internal/encoding` | `internal/encoding` | UTF-8 / GBK 自动解码、ANSI 剥离、`\r` 覆盖、控制字符清理、单行 2000 rune 截断 |
| `internal/reducer` | `internal/reducer` | R1–R8 各占一个文件 + `pipeline.go` 编排 + `info.go`（FTS 信息行判定） |
| `internal/classify` | `internal/classify` | 按设计优先级识别 pytest / jest / gotest / cargo / stack / diff / json / log / text |
| `internal/digest` | `internal/digest` | `facts.go`（8 项事实 + 校验 + 数字格式化）、`render.go`（预算分配与渲染） |
| `internal/store` | `internal/store` | `store.go`（schema/迁移）、`runs.go`、`blobs.go`（zstd + GC）、`fts.go` |
| `internal/recall` | `internal/recall` | 摘要 / 行区间 / grep（FTS 候选 → 验证 → 回退扫描）、上下文块合并、翻页 |
| `internal/mcp` | `internal/mcp` | 换行 JSON-RPC 2.0 stdio 服务器，三工具 + ping |
| `internal/stats` | `internal/stats` | 聚合、文本/Markdown 报告 |
| — | `internal/engine` | 一次 run 的编排器（设计稿未单独列包，把 §5.1 流程集中在这里） |
| — | `internal/token` | 启发式 token 估算 |
| — | `internal/llm` | 可选润色（P2） |
| — | `internal/config` | TOML 配置与默认值 |
| — | `internal/version` | 版本元数据（ldflags 注入） |
| `bench/` | `bench/` | 300 例语料生成器 + 评测驱动 + 报告/基线；生成器与驱动都在 `package main` |

## 2. 一次 `run` 的数据流

```
engine.Run
 ├─ (--raw) runner.Run(Inherit) —— 不捕获、不落库，直接返回子进程退出码
 ├─ persist 准备：NewRunID → CreateRun(ts, cmd, cwd, label)
 ├─ ingest.NewSink（临时 spool 文件，0600）
 ├─ runner.Run —— 两路 os.Pipe → 各自 goroutine 按 '\n' 读行 → channel → 主循环按到达顺序调用 sink.Add
 │     · 每一行：RawBytes += rawLen；RawLines++；解码（UTF-8 或 GBK）；stderr 加 "[stderr] "；
 │       spool 写一行；更新 head/tail 环形缓冲；累计 EstRawTokens
 │     · 超时：kill 进程组（Unix 为 -pgid 的 SIGKILL；Windows 为 Process.Kill）→ 退出码 124
 │     · Unix 信号：SIGINT/SIGTERM 转发给进程组；第二次信号或 ctx 取消 → 强杀；Windows 收到 Ctrl+C 即 Kill
 │     · 子进程退出后最多给 500ms 让管道读空，防止孙进程占住管道导致挂起
 ├─ sink.Close() → spoolPath（defer Cleanup 删除）
 ├─ 分支：
 │     spool 写失败 → FallbackOutput（首尾环形缓冲）原样输出，mode=passthrough
 │     二进制（含 NUL）→ 原字节透传（不追加换行、不加前缀），mode=raw，只存标记
 │     ForceRaw（MCP raw）或 EstRawTokens < budget/2 → 全文透传（passthrough/raw）
 │     否则 digest 模式：
 │       1) SampleSpool（前 128KB + 后 32KB）→ classify.Detect → kind
 │       2) 写原文：spool → 64KB 分块 → zstd → blobs 表（一个事务）
 │       3) pass 2（独立 goroutine，3 秒超时，panic 恢复，每行检查 cancel 标志）：
 │            EachLine(spool) → Pipeline.Feed
 │              · low := ToLower(line) 后先做子串预筛，再进正则（见 §7 性能）
 │              · OnInfo 回调批量 400 行写 lines_fts（上限 index_max_lines=200000）
 │            → Pipeline.Finish() → Findings
 │       4) digest.Render(Input{...}) → 预算内摘要 + Facts + 事实校验
 │       5) 可选 --llm：要求重写 → digest.Verify 全过才采用，否则回退（记 llm_fallback）
 │       6) SaveDigest + FinishRun（mode / kind / reducer_stats / token 统计）
 └─ 返回 Result（CLI 负责打印：文本摘要或 --json；退出码映射见 §6）
```

### 2.1 行归并与编号

- `stdout` / `stderr` 各一条管道、各一个读 goroutine，行通过 channel 进入主循环，**按到达顺序**写入 spool；stderr 行加 `[stderr] ` 前缀（D5）。
- spool 中每行以 `\n` 结尾；原最后一行无换行时补一个（`raw_bytes` 仍按子进程原始字节计）。
- 行号从 1 开始，按 spool 行序。pass 2、blob 扫描、`lines_fts.line_no` 共用同一编号口径。

## 3. Reducer 管线（单遍流式）

`Pipeline.Feed(rawLine)` 的判定顺序：

1. `encoding.Normalize`（R1：ANSI/CR/控制字符/2000 rune 截断；幂等，截断标记 `...[line truncated]`）。
2. 空行：关闭打开的 diff / 栈块。
3. `low := ToLower(clean)`；FTS 信息行回调（`isInfoLineLow` 先过 `infoHints` 子串预筛，再跑 `infoLineRe`）。
4. 首个非空行以 `{` / `[` 开头 → 进入 JSON 累积模式（最多缓冲 4 MB；超出只保留前 4 MB 用于提取顶层键）。
5. **diff 状态机**（R8）：`diff --git` 或 `--- a/` + `+++ b/` 激活；`@@` 记录 hunk 头；`+`/`-` 计数；空行或非 diff 行退出。diff 内行不再进入其它 reducer。
6. **栈状态机**（R3）：`Traceback (most recent call last):`、`goroutine N [..]:`、`stack backtrace:`、或首个缩进的 `at ...` 行触发；按 Python / Java / Node / Go / Rust 各自的帧特征收帧；结束条件为块内空行或非帧的非缩进行。**处于测试失败块（pytest 段 / jest `●` 块）内时不启动栈块**，避免把 jest 的 `at ...` 帧抢走。
7. 普通行：
   - 摘要候选：`genericSummaryRe`（`Found N errors`、`N errors`、`BUILD SUCCESSFUL`、`Successfully built`、`N warnings`），先过 `genericSummaryCandidate` 预筛；
   - `noteError`：预筛（`noteHints` + `E ` 前缀 + `✕●`）后跑 `strongErrRe` 记 `first_error`；再按需记 `KeyLines`（≤12 条唯一模板）；
   - 警告计数（`warn`/`deprecat` 子串预筛后才跑正则）；
   - **R5 测试解析**（pytest / jest / go test / cargo 四套模式 + 摘要解析；`testHints` 预筛）；
   - **R7 诊断**（rustc 头 + `-->`、tsc 两种格式、gcc/clang、`file:line:col: msg` 通用、`file:line: error:`；诊断后的代码片段/caret/help 行作为装饰消费，不进重复统计）；
   - **R4 去重**（未被 R5/R7 消费的行）：`DedupeKey` = UUID/0x 十六进制（仅在疑似时走正则）→ 手写数字扫描器替换 `<n>` → 压缩空白；每模板保留首次文本、次数、类别（warning/error/other），最多 20000 个键；
   - 尾部 8 行快照（`Tail`）。

`Finish` 收尾：关闭打开的栈（相同块按签名合并为 `Count`）、JSON 形态（R6：`json.Decoder` UseNumber，按 key 排序保证确定性，深度 ≤3，数组一行 `[N items] first: {f1, f2}`，字符串 >200 rune 截断并标注原长）、diff、测试（合并“正文块有行号 + 短摘要行有消息”的失败项）、诊断分组、去重排序（warning/error 优先、次数降序、首次行号升序）、摘要选择（测试摘要 > 通用摘要行）。

### 3.1 分类器

按设计稿优先级：pytest → jest → go test → cargo → stack → diff → json → log → text。测试/构建类尽量用强特征（pytest 会话标题/`FAILED ` 行；jest `Tests:`/`Test Suites:`；`=== RUN` / `--- FAIL:`；`error[E\d+]` / `test result:`）。JSON 对 `[` 开头要求第二个 token 像 JSON（`{ [ " ]`、标量 + `,`/`]`），避免把 `[2026-12-26 ...]` 日志前缀误判。日志判定：时间戳行或 level 标记占非空样本行 ≥30% 且 ≥2 行。

## 4. 摘要渲染与预算（`internal/digest`）

头部格式固定：

```
[outgist <id>] <cmd ≤64 字符>   exit <code>   <raw 人类可读> / <行数> lines -> <digest 大小>  (~<cut>% cut, ~<saved> tokens saved)   <耗时>
```

- 头部是自指的（包含 digest 字节数与 token 数），用不动点迭代 8 次收敛。
- 预算默认 1500（300–8000）。**头部、`omitted` 行、`full` 行永不裁剪**，cmd 在预算 <600 时截到 40 字符。
- 区块按优先级填充（每项按 token 估算，中文按 rune 数 ×0.75）：
  `failures(100) > diagnostics(96) > stack(94) > notes(92 无结构化区块时) > diff(90) > json(88) > duplicates(70) > notes(66 有结构化区块时) > tail(50)`。
  多行项目（栈块、diff 文件+hunk）作为整体加入；放不下则整块跳过并计入 hidden。`failures` 最多列 25 条、`diagnostics` 最多 30 行、`diff` 最多 40 个文件且仅 churn 前 3 显示前 4 个 hunk、`json` 最多 90 行。
- 页脚固定两行：
  `omitted  <未在摘要中呈现的原始行数> lines · <折叠行数> duplicate lines folded · <栈省略帧> stack frames · <未展示条目> items not shown [· <N> long lines truncated]`
  `full     outgist recall <id> --grep "<hint>"   |   outgist recall <id> --lines <a>-<b>`
- **8 项契约事实**由 `digest.Verify` 检查：退出码、首条错误（脱敏并截到 240 rune）、首个 `file:line`、汇总行（脱敏并截到 380 rune）、耗时、`[outgist <id>]`、`outgist recall <id>`、`\nomitted  ` 行、原始字节/行数。渲染后若仍缺项，会插入 `location` / `summary` / `first_error` 修复行（可能略超预算并置 `budget_realloc`）。
- 渲染后若仍 > 预算，最多重试 3 次收紧内容预算；300 例基准实测最大 860 tokens（远低于 1500）。
- R2 脱敏只在渲染时应用（头部 cmd、hint、所有区块文本都过一遍），`Redact` 幂等；原文与 FTS 保留原样。

### 4.1 与设计稿的差异

| 设计稿 | 实现 | 原因 |
|---|---|---|
| 预算固定分配 12% / 60% / 23% / 5%，裁剪顺序为尾部 → 条目 → 头部 | 头部/页脚固定保留，其余区块按优先级贪心填充；放不下整项跳过 | 等价于“尾部最先被砍、条目其次、头部最后”，同时避免半截栈块/半个 JSON 行；实现更确定、可测 |
| p95 摘要 ≤1650（预算 +10%） | 目标直接 ≤ 预算（实测 p95 634） | 更严格 |
| 不可裁的 8 项事实 | 全部实现并有 `Verify` + 修复行；`first_error`/`summary` 缺失时有占位文本 | — |
| diff：仅保留改动最多的 3 个文件的 hunk 头 | 列表最多 40 个文件；hunk 头取 `Added+Removed` 降序前 3 的前 4 个 | 与设计一致，另加上限防超长 |
| 栈：顶部 3 + 底部 8 + 工作区帧 | 同；另外相同栈块合并为 `×N`，各块头去重 | 实测重复 traceback 很常见 |
| JSON 深度 ≤3 | 根对象展开 3 层（`depth+1 >= 3` 折叠为 `{object, N keys}`）；数组不展开子项，仅长度 + 首元素字段名 | 与设计描述一致 |

## 5. 存储与召回

### 5.1 SQLite（`$OUTGIST_HOME/outgist.db`，WAL，`busy_timeout=2000`，`synchronous=NORMAL`，单连接）

Schema 与设计稿 §4 完全一致（`runs` / `blobs` / `lines_fts` / `digests` / `meta`，`lines_fts` 为 FTS5 虚表，`run_id`、`line_no` 为 UNINDEXED，`unicode61`）。`modernc.org/sqlite v1.64.0`（SQLite 3.54.1）**内置 FTS5**，已在 `store_test.go`、`outgist doctor`（建表 + 插入 + MATCH 往返）与本机实测验证；若某平台建表失败，会自动降级为 `fts=false`，召回只用全量扫描。

- 写入顺序：`runs` 初始行 → `blobs`（一个事务，每 64KB 一块，`INSERT OR REPLACE`）→ pass 2 期间每 400 条信息行一个事务写 `lines_fts` → `digests`（UPSERT）→ `runs` 终态更新。FTS 写入失败只警告并停止索引，不影响摘要。
- GC：`DeleteRuns` 在单事务内删除 `blobs`、`lines_fts`（按 `run_id` DELETE）、`digests`、`runs`；`GC(now, maxAge, maxStoreBytes)` 先按时间删，再按压缩后 blob 总量（`SUM(LENGTH(zdata))`）从最旧开始删。
- 权限：目录 0700、db 0600（`os.Chmod`；Windows 忽略）。

### 5.2 Recall 两条路径

- **摘要**：`--grep` 与 `--lines` 都未给 → 返回 `digests.body`。
- **行区间**：流式解压 blob、按行号收集 `[start,end]`（`--after-line` 会抬高 start），组装时按 `maxBytes`（默认 8192）截断并输出 `... [truncated at N bytes; continue: outgist recall <id> --lines a-b]`。
- **grep**（大小写不敏感子串；`--regex` 强制全量扫描）：
  - 路径 A：`SearchFTS` 取候选行号（FTS5 phrase 查询，最多 1000 条）→ 流式读 blob 只取这些行的原始文本做**子串验证**（FTS 分词命中不等于子串命中）→ 验证通过的集合视为“已知匹配行”，再流式扫描一次收集带 `-C` 上下文的块；
  - 路径 B：FTS 无候选、验证为空、`--regex`、或 FTS 报错 → 单遍流式匹配 + 环形上下文缓冲，直接产出匹配与合并后的块；
  - 输出带行号 `行号 | 文本`，头部 `[outgist recall @ lines a-b, c-d]  grep "..." · N matches · run <id>`；按 `maxBytes` 截断时给出 `--after-line` 续页提示；`--json` 返回 `{id, mode, text, matches, lines, total_matches, truncated, next_after_line?}`。
- 限制/边界：单行输出截到 8000 rune 并标注 `…[line clipped]`；扫描在收集量超过 `2×maxBytes+16KB` 后提前结束（输出必然已截断）；`--no-store` 或二进制 run 没有 blob，`recall` 的 grep/行模式返回 `mode=unavailable` 并附摘要。
- **FTS 完整性说明**：FTS 只索引信息行；若某词**同时**出现在信息行与非信息行，FTS 命中并验证成功后会走路径 A，返回的是信息行上的匹配（非信息行上的同词行不会出现在这次结果里）。要强制全量扫描可用 `--regex`（如 `--regex --grep "literal.text"`，注意转义）或等 FTS 未命中时自动回退。这是设计稿“FTS 命中即定位区间”的直接后果，文档如实记录。

## 6. 退出码、信号、超时

- 正常退出：`outgist run` 进程退出码 = 子进程退出码（CLI `engine.ExitCodeForProcess`）。
- 超时：杀掉子进程（组）→ 结果退出码 124；即使输出很小也强制进入 digest 模式，摘要里有 `note  timed out after ...` 与 `exit 124`。
- Unix 信号：首次 `SIGINT`/`SIGTERM` 转发给子进程组（`Setpgid` 后 `kill(-pid, sig)`），第二次强杀；子进程若被信号终止，数据库记 `-signal`，CLI 映射为 `128+signal`。
- Windows：`os.Interrupt` → `Process.Kill()`；没有实现 `GenerateConsoleCtrlEvent` 透传（差异项）。CTRL_CLOSE 等控制台事件未处理。
- `--raw`：直接继承 stdio，`outgist` 不触碰输出、不建 run 记录。

## 7. 性能：现状、瓶颈与后续方向

实测（Windows 本机，预算 1500）：

| 场景 | 子进程耗时 | outgist 内部 wall | 结果 |
|---|---:|---:|---|
| 300 例基准（中位 50KB 左右） | ~70–120 ms | 中位 17 ms / p95 42 ms | 摘要 |
| 10 MB 中文日志（116k 行） | 117 ms | 591 ms | 摘要（1.4 KB） |
| 80 MB 中文日志（971k 行） | 517 ms | 3827 ms → 触发 3s 上限 | 首尾 256KB 环形缓冲透传（524 KB），峰值 RSS 33.7 MB |

已做的优化（10 MB 样本 9.3s CPU → 1.6s CPU）：

1. 所有热路径正则前加子串预筛（`infoHints` / `testHints` / `diagHints` / `noteHints` / 摘要候选）。最初 10 MB 的 profile 显示 92% CPU 在 `regexp.tryBacktrack`（近百条 `(?i)` 分支的长行匹配）；预筛后普通日志行不再进入正则。
2. R4 去重键改用手写数字扫描器（替换 5 个 `ReplaceAllString` 正则），仅在疑似 UUID / `0x` 时用正则。
3. FTS 只对信息行调用 `OnInfo`，400 行一个事务。

仍然偏慢的原因与方向：

- 每行仍有 `Sanitize`（逐 rune）、`strings.ToLower`、3–4 次 `containsAny`（约 50 个子串线性扫描）、`DedupeKey` 的 `Fields/Join`；80 MB 级别 3.8s 的耗时主要在这里。方向：字节级 ASCII 快路径、单遍多模式匹配（trie/AC）、按字节切片延迟解码、每行分配复用。
- `zstd` 编码 + SQLite 写入在 10 MB 上约占 200 ms；可以批量提交、并发编码。
- 3 秒上限（`pass2Timeout`，可用 `OUTGIST_COMPRESS_TIMEOUT_MS` 覆盖）按设计稿实现，因此**超出吞吐预算的输出会降级为环形缓冲透传**而不是继续跑。设计稿“1 GB < 3 秒”在本实现上不成立，属于明确的未达标项。

## 8. 关键实现决策补充（与 ADR D1–D7 的对应）

| ADR | 实现 |
|---|---|
| D1 摘要/原文分离 | `digests` 与 `blobs` 独立表；`--no-store` 只跳过 blobs 与 FTS，摘要仍入库 |
| D2 确定性 | 无随机、无并发写、map 输出全部排序；`digest_test.go` 断言同输入两次 Render 字节一致，`reducer_test.go` 断言 Pipeline 两次结果 `DeepEqual` |
| D3 小输出透传 | `EstRawTokens < budget/2` → passthrough（超时除外）；原样输出 spool 文本（stderr 带 `[stderr] ` 标记） |
| D4 纯 Go SQLite | `modernc.org/sqlite`（无需 cgo）；交叉编译 linux/amd64、darwin/arm64、windows/amd64、windows/arm64 均已验证可构建 |
| D5 两路管道 | 已实现；行级归并，半行不交错；`Mem` 观察：读缓冲 + channel 缓存有限 |
| D6 摘要尾部召回提示 | 页脚固定两行；`run_id` 为 6 位 hex，分配时查重 |
| D7 FTS + 扫描 | 已实现；`index_max_lines` 默认 200000，`SearchFTS` 候选上限 1000 |

其他细节：

- 工作区判定：从 cwd 向上最多 16 层找 `.git`（不 spawn `git`，避免每轮几十毫秒开销）；找不到了用 cwd。栈帧路径与工作区根做前缀匹配（Windows 下大小写不敏感）。
- 二进制判定：任一行含 NUL 字节即视为二进制；整条流原样透传、不落原文，只写一条 run 记录与标记摘要。
- 超长单行：ingest 阶段按 4 MB 拆分（不破坏 UTF-8 边界）；摘要阶段 R1 截到 2000 rune 并在页脚注明 `N long lines truncated`。
- MCP 的 `run` 使用 `cmd /C` / `sh -c` 执行整条命令字符串；`stdout` 只写协议消息，日志走 `stderr`；请求串行处理。
- 配置：`$OUTGIST_HOME/config.toml`（`budget_tokens`、`index_max_lines`、`retention_days`、`max_store_mb`、`default_timeout_sec`、`[llm]`）；配置文件损坏时 `run` 仍用默认值继续（打印警告），其他子命令报错。
- 未实现（v0.1 明确不做 / 留待后续）：`--exact-token`（tiktoken）、`--json-path`、`--stdin`、hook 自动写入配置、Windows 控制台 Ctrl 事件透传、向量检索、Web UI、真实 LLM 联调。
