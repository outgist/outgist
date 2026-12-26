# 基准测试说明（BENCHMARK）

> 所有数字都来自本仓库的 `bench/` 驱动与当前 `bin/outgist` 的真实端到端执行；原始数据见 `bench/results.json`、`bench/report.md`、`bench/cases.jsonl`、`bench/baseline.json`。

## 1. 语料构成（300 例，确定性生成）

语料由 `bench/corpus.go` 用固定种子生成，**全部是合成输出**，没有直接采集真实仓库日志。这样做的原因是离线、可复现、可公开标注 ground truth（必留事实与召回期望行号）；代价是真实世界的怪异格式覆盖不足（见 §6）。

| 类别 | 数量 | 生成内容 | 变体 |
|---|---:|---|---|
| pytest | 60 | 会话头、PASSED 进度、重复 `DeprecationWarning` 块、FAILURES 段（断言代码 + `E` 行 + `file:line: ErrType`）、short summary、`==== N failed, M passed ... ====` | 失败数 0–20（约 1/4 全通过）；规模 1×–4× |
| jest | 50 | `PASS/FAIL suite`、`✓/✕` 行、`●` 失败块（Expected/Received 或 TypeError + 帧）、`Tests:/Test Suites:/Time:` 摘要 | 全通过 / 1–4 个失败 suite；3 档规模 |
| go test | 20 | `=== RUN`/`--- PASS`、`--- FAIL`（前一行带 `parser_test.go:line: msg`）、`FAIL`/`ok` 包行 | 失败 0–5 |
| cargo test | 12 | `test ... ok/FAILED`、`---- stdout ----`、`panicked at src/parser.rs:42:9`、`test result: FAILED. ...` | 失败 0–3 |
| rustc 诊断 | 8 | `warning: unused variable` + `-->`，多条 `error[E0308]/error[E0425]` + 代码片段，`error: could not compile ... due to N previous errors` | 14–49 个错误 |
| Python 栈 | 20 | 70–180 帧的 Traceback，重复 1–3 块，底部为工作区风格路径，末尾 `KeyError: 'refund_id_<seed>'` | 块数决定重复折叠 |
| Java 栈 | 15 | `Exception in thread ... IllegalStateException: order N is locked` + 120–300 帧 + `Caused by: SQLTimeoutException` + `... 12 more` + 第二段异常 | — |
| Node 栈 | 15 | `TypeError: ... token_<seed>` + 80–240 帧 + 底部 `server.js:88:10` | — |
| git diff | 20 | 12–60 个文件；首个文件 60–540 行改动、3 个 hunk（含 `func HandleOrder_<seed>` 上下文）；其余文件小改动 | 1×–3× 规模 |
| JSON | 20 | 40–700 项的 `{meta, pagination, data:[...]}` 或根数组；含中文长简介、嵌套对象、数组 | 5 例根数组 |
| kubectl describe | 20 | pod 详情（CrashLoopBackOff / OOMKilled / 重启次数 / 大量 annotations）+ 60–220 行 Events | — |
| 中文日志（UTF-8） | 20 | 带时间戳的 `信息/警告/错误` 日志，重复同步行、库存不足警告、订单处理失败错误 + 异常堆栈，末行 `共处理 N 条订单，失败 M 条` | 500–2300 行 |
| 中文日志（GBK） | 20 | 同上，文件字节用 GBK 编码（输出经真实管道传给 outgist） | 同上 |

每个 case 的标注（`bench/cases.jsonl`）：

- `required_facts`: 对摘要文本的正则列表。**所有 case 都带 4 条基础契约**（头部行含退出码/字节/行数/压缩率/token 节省/耗时、`omitted` 行、`outgist recall` 提示、exit 精确值），再加 2–4 条 case 特有的事实（汇总行原文、首个 `file:line`、首个失败测试名/首个错误消息、关键计数、诊断分组头等）。总计 **2114 条**。
- `questions`: 1–3 个召回问题 `{grep, expected_lines}`。`expected_lines` 是生成器记录的行号集合（该 grep 在原文里所有可接受的答案行）。
- `exit_code`: 子进程应返回的退出码，由 `__replay --exit N` 真实返回。

## 2. 单例执行方式

```
outgist run --budget 1500 --json -- <abs path to outgist> __replay --exit <case.exit_code> <fixture file>
```

- 每次都是独立的 `outgist` 进程 + 一个真实子进程（`outgist __replay` 把夹具字节写到 stdout 并以指定码退出）。无 mock、无进程内调用。
- 解析 `--json` 输出得到 `id/mode/kind/bytes_in/bytes_out/tokens_in/tokens_out/duration_ms/wall_ms/truncated/digest`。
- **事实检查**：`required_facts` 每条正则对 `digest` 求值，命中即得分。
- **召回检查**：每个问题执行 `outgist recall <id> --grep <grep> --json --max-bytes 8192`，解析 `matches`。`hit@1` = 第一个返回的匹配行在 `expected_lines` 中；`hit@3` = 前三个匹配行中至少一个在 `expected_lines` 中。
- **压缩率**：`cut = 1 - bytes_out / raw_bytes`，`raw_bytes` 是夹具原始字节数（GBK case 为 GBK 字节数），`bytes_out` 是 UTF-8 摘要字节数。
- **开销**：`overhead_ms = wall_ms - duration_ms`。`wall_ms` 由 outgist 自己在 `engine.Run` 入口/出口计时（覆盖 ingest、zstd、SQLite 写入、FTS 索引、reducer、渲染、落库），`duration_ms` 是子进程运行时长。**不含**操作系统创建 outgist 进程的时间；后者体现在 `latency_ms`（bench 侧墙钟）。
- token 为内置启发式估算（ASCII/4 + 非 ASCII×0.75，±15%）。

## 3. 结果（300 例，budget=1500，Windows 11 / amd64 / Go 1.27.5）

### 3.1 总体

| 指标 | 实测 |
|---|---|
| cases / errors / 非 digest 模式 | 300 / 0 / 0 |
| 原始总量 → 摘要总量 | 12,974,708 B (12.4 MB) → 447,956 B (437.5 KB)，总压缩 96.5% |
| 字节压缩率（中位数 / 均值 / 范围） | **94.0%** / 92.2% / 49.8%–99.9% |
| 摘要 tokens（p50 / p95 / max） | **329 / 634 / 860**（预算 1500） |
| 输入 tokens p50 | 6,045 |
| 契约事实覆盖率 | **100.00%**（2114 / 2114） |
| recall hit@1 / hit@3 | **100.00% / 100.00%**（587 / 587） |
| 退出码一致 | 300 / 300 |
| 端到端时延 p50 / p95（含进程创建） | 163.4 ms / 193.7 ms |
| outgist 内部开销 p50 / p95 | **17.0 ms / 42.1 ms**（p95 占子进程耗时 63.3%） |

### 3.2 分类别

| 类别 | 例数 | 中位压缩率 | 事实覆盖 | hit@1 | hit@3 | tokens p50 / p95 | 时延 p95 |
|---|---:|---:|---:|---:|---:|---:|---:|
| pytest | 60 | 95.9% | 100% | 100% | 100% | 321 / 661 | 192 ms |
| jest | 50 | 94.8% | 100% | 100% | 100% | 250 / 363 | 170 ms |
| go | 20 | 95.3% | 100% | 100% | 100% | 172 / 244 | 170 ms |
| rust | 20 | 81.1% | 100% | 100% | 100% | 247 / 596 | 164 ms |
| stack | 50 | 88.4% | 100% | 100% | 100% | 532 / 857 | 167 ms |
| diff | 20 | 91.1% | 100% | 100% | 100% | 453 / 512 | 164 ms |
| json | 20 | 99.4% | 100% | 100% | 100% | 182 / 182 | 205 ms |
| kubectl | 20 | 88.1% | 100% | 100% | 100% | 631 / 634 | 177 ms |
| chinese | 40 | 98.3% | 100% | 100% | 100% | 409 / 410 | 199 ms |

观察：

- 压缩率最低的是 rustc 诊断（81.1%）与 kubectl（88.1%）/ stack（88.4%）：前者的诊断列表逐条都是信息，后者每行 Events/Warning 都重要；这类输出"信息密度高"，本就压缩空间有限。
- 摘要 token 的 p95 只有 634：300 例语料中多数输出在 30–600 KB，区块填不满 1500 预算。预算真正吃紧时的裁剪行为由 `internal/digest` 的单元测试覆盖（60 个失败、预算 500 → 只列部分失败并给出 `+N more failures`，token ≤ 110% 预算）。
- 所有问题 hit@1 = hit@3：生成的问题 grep 词通常唯一指向答案；「非索引行 → 全量扫描」的路径也被 jest 的 `Expected: 401`、中文日志、JSON 字段行等题目覆盖。

### 3.3 大输出与内存

| 输入 | 子进程耗时 | outgist wall | 结果 | 峰值内存（采样） |
|---|---:|---:|---|---:|
| 10 MB 中文日志（116k 行，预算 1500） | 117 ms | 591 ms | digest：1,408 B / 354 tokens，3 秒内 | — |
| 80 MB 中文日志（971k 行，预算 1500） | 517 ms | 3,827 ms → 触发 3 s 上限 | passthrough：首尾环形缓冲 524,342 B / ~131k tokens（失败原因：摘要阶段超时） | 33.7 MB |

80 MB 用例的兜底输出**不是摘要**（首尾各 256 KB 原始行），只验证了"超时不能让用户命令失败、也不能不输出"。这正是设计稿 §5.1 第 6 步的兜底语义，但它也说明当前吞吐（约 21 MB/s）距离设计稿"1 GB 日志两遍 < 3 秒"很远。

## 4. 与设计验收线的对照

| 指标 | 设计目标 | 实测 | 结论 |
|---|---|---|---|
| 字节压缩率中位数 | ≥ 90%（挑战 97%） | 94.0% | 达标（未到挑战线） |
| 摘要 token 中位数 / p95 | ≤ 1500 / ≤ 1650 | 329 / 634 | 达标（远低于预算） |
| 8 项契约事实覆盖率 | ≥ 98% | 100%（2114/2114） | 达标（合成语料） |
| recall hit@3 | ≥ 95% | 100%（587/587） | 达标（合成问题） |
| 任务成功率 A/B | 非劣（差 ≤3pp） | 未测 | 缺真实模型 + 真实任务 |
| 额外开销 p95 | ≤ 40 ms 且 ≤ 1.5% | 42.1 ms；占比 63.3% | 绝对耗时接近目标；占比只对长命令有意义 |
| 常驻内存 | ≤ 25 MB | 80 MB 输入峰值 33.7 MB | **未达标** |
| 退出码/信号一致 | 100% | 300/300 退出码；信号路径有 Unix 单测/逻辑但未在 CI 做真实信号注入 | 部分验证 |
| 默认模式外网请求 | 0 | 0（`net/http` 仅在 `internal/llm`） | 达标 |
| 1 GB 两遍流式 < 3 s | 是 | ~21 MB/s，80 MB 即降级 | **未达标** |
| 300 例真实仓库 E2E | 3 个真实仓库 | 仅合成语料 | **未做** |

## 5. 复现

```bash
go build -o bin/outgist ./cmd/outgist
go run ./bench -bin ./bin/outgist -md bench/report.md -json bench/results.json   # 全量，Windows 本机约 1m40s
go run ./bench -bin ./bin/outgist -write-cases bench/cases.jsonl                 # 仅导出 300 条标注
go run ./bench -cases 20 -baseline bench/baseline.json                       # 生成 20 例门禁基线
go run ./bench -check bench/baseline.json                                    # CI 门禁：自动跑基线 case 数
```

- 20 例门禁基线：`bench/baseline.json`（中位压缩 92.1%，事实 100%）。`-check` 在同一 20 例子集上比较，中位压缩率、事实覆盖率、hit@3 任一 **下降超过 2 个百分点** 或出现 error 即退出码 1。
- 时间/内存相关字段（latency、overhead）**不参与**门禁比较（机器相关）。
- `bench/results.json` 保存每个 case 的 `facts_missed` 与 `recall_misses`，便于定位回归。
- 大样本脚本不在仓库里（临时文件约 80 MB）；可用任意重复日志夹具按 §3.3 的命令复现，80 MB 用例按 `wall_ms` 字段判断是否触发 fallback（`mode=passthrough` + warnings 含 `exceeded`）。

## 6. 局限与诚实的空白

1. **合成语料偏差**：格式由我们按常见工具的输出习惯编写，正好也是解析器针对的格式；真实世界里的自定义 reporter、颜色控制序列、非标准堆栈格式、超长单行、混合编码都可能降低效果。解析器对"不认识"的输出会安全回退（只做去重/首错/尾部），不会崩溃或丢退出码，但压缩率会低不少（类似 rustc 诊断的 81%）。
2. **召回问题是生成的**：grep 词与期望行由同一生成器给出，100% 命中率主要证明"存储 → FTS/扫描 → 翻页 → 输出"链路可靠与偏移量正确，不代表真实 agent 的提问分布。真实查询里常见的模糊需求（"哪个文件导致超时"）需要多步 recall，本 harness 不评估。
3. **token 为估算**：没有接入真实 tokenizer；英文/代码通常高估 0–10%，中文约 ±15%。
4. **没有任务成功率 A/B**：没有真实模型调用，无法验证"摘要 vs 截断/原文"对修 bug 成功率的影响。
5. **未测并发**：多个 outgist 进程同时写同一个 DB 只靠 WAL + `busy_timeout=2000` 兜底，没有压力测试。
6. **信号/超时**：超时逻辑在 `engine_test.go` 用真实子进程测了两次（timeout → 124），Unix 信号转发与 `-signal` 记录没有做自动化真实信号注入测试（Linux CI 上也未跑）。
7. **大输出**：只有 10 MB / 80 MB 两个中文日志样本；没有 1 GB 端到端。

## 7. 结果文件

| 文件 | 内容 |
|---|---|
| `bench/cases.jsonl` | 300 条 case 标注（类别、kind、种子、编码、退出码、必留事实正则、召回问题与期望行号） |
| `bench/results.json` | 汇总 + 每例明细（含 misses） |
| `bench/report.md` | 最近一次运行的自动报告（即本文件 §3 的来源） |
| `bench/baseline.json` | 20 例门禁基线 |
