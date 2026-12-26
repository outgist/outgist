# Changelog

## v0.1.0 — 2026-12-26

首个可用版本（本地完成，尚未发布）。纯 Go 单二进制（`CGO_ENABLED=0`）。

### 新增

- `outgist run [--budget] [--label] [--raw] [--no-store] [--timeout] [--llm] [--json] -- <cmd...>`
  - 两路管道按行归并 stdout / stderr（stderr 行加 `[stderr] ` 标记），退出码 / Unix 信号 / 超时（124）透传
  - UTF-8 / GBK 自动解码、ANSI 清理、`\r` 覆盖行只留终态、单行 2000 rune 截断
  - 原文 64 KB 分块 zstd 压缩存入本地 SQLite；小输出（< 预算一半）原样透传
  - 确定性 8 段 Reducer：归一化、脱敏、栈折叠、去重计数、测试汇总（pytest / jest / go test / cargo test）、JSON 骨架、编译诊断（rustc / tsc / gcc / go vet）、diff 摘要
  - 预算内摘要（默认 1500 tokens，300–8000）与 8 项契约事实校验 / 自动修复
  - `--llm` 可选润色（OpenAI 兼容，BYOK，默认关闭；事实校验不通过即回退）
  - 摘要阶段 3 秒上限 + panic 恢复 → 首尾环形缓冲兜底
- `outgist recall <id>`：摘要视图、`--lines A-B`、`--grep`（`-C` 上下文、`--regex`、`--after-line`、`--max-bytes` 翻页、`--json`）；FTS5 信息行候选 + 子串验证，未命中回退全量流式扫描
- `outgist list` / `outgist show <id>` / `outgist stats [--since] [--md]` / `outgist gc` / `outgist doctor`
- `outgist mcp`：stdio 换行 JSON-RPC 2.0 服务器，工具 `run` / `recall` / `list_runs`
- `outgist hook install <shell|powershell|claude-code|codex>`（只打印片段）
- `bench/`：300 例确定性合成语料（9 类，含 GBK）、端到端评测驱动、markdown 报告、20 例 CI 门禁基线
- 测试：encoding / token / classify / reducer / digest / store / recall / engine（真实子进程：超时、GBK、二进制、脱敏不落摘要等）/ mcp 协议 / stats
- 发布配置：GitHub Actions CI（ubuntu / windows / macos）与 release、goreleaser v2、`install.sh` / `install.ps1`、Makefile、MIT LICENSE

### 与设计稿的已知差距

- 大输出吞吐约 21 MB/s：80 MB 日志即触发 3 秒上限走环形缓冲兜底（设计目标 1 GB < 3 s 未达成）
- 80 MB 输入峰值内存 33.7 MB（目标 ≤ 25 MB）
- Go 1.26（依赖要求；设计稿写 1.24）
- `--exact-token`、`--json-path`、`--stdin` 未实现
- `--llm`、MCP 未在真实客户端/真实模型上联调；基准语料为合成数据
- Windows 控制台 Ctrl+C 事件透传仅用 `Process.Kill`，未使用 `GenerateConsoleCtrlEvent`
