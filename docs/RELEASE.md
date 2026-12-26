# 发布前检查清单（RELEASE）

> **当前状态：尚未发布。** 按用户要求，本项目目前只在本地完成开发与验证，没有推送到任何远程、没有创建 GitHub Release、没有对外宣传。本清单是给"准备发布时"用的，按顺序执行即可。

## 0. 发布前必须确认/修改

- [x] **命名与重名检查**：2026-12-26 已核查并确定产品名 `outgist`、owner `outgist`（仓库 `outgist/outgist`）。原拟定名 `sqz` 与 GitHub 上 `ojuschugh1/sqz`（686 Star，同定位）重名且 `github.com/sqz-dev` 为他人账号，已弃用；`outgist`、`outgist-dev` 当日在 GitHub 用户、npm、crates.io 均空闲，发布前再复查一次。
- [x] **命名空间已落地**：全仓库已使用 `github.com/outgist/outgist` 作为 module path 与下载地址（`go.mod`、`README*`、`docs/*`、`install.sh`、`install.ps1`、`.goreleaser.yaml`、`.github/workflows/*`）。发布前确认 GitHub owner `outgist`（组织或个人账号）已注册、仓库已创建；如最终 owner/repo 有变，全局替换：
  ```bash
  grep -rn "github.com/outgist/outgist" --include="*.{go,md,yml,yaml,sh,ps1}" .
  grep -rni "sqz" --include="*.{go,md,yml,yaml,sh,ps1}" .   # 应无输出（历史说明除外）
  ```
  改完跑 `go mod tidy && go test ./...`。
- [x] **owner 占坑（`outgist` 与 `outgist-dev` 均已注册）**：2026-12-26 已在 GitHub 创建两个组织（均属账号 `latadaoren`）：
  - `outgist`：Organization，id `373775534`，created `2026-12-26T06:47:26Z`；已创建公开仓库 `outgist/outgist`（id `1512237726`，public，默认分支 `main`，2026-12-26T07:21:48Z 创建）并推送本地 `main`（HEAD `e88a120`，7 个提交；未打标签、未发 Release）；已设描述与 topics（`golang`、`cli`、`mcp`、`ai-agents`、`context-engineering`、`developer-tools`、`llm`）；
  - `outgist-dev`：Organization，id `373777765`，created `2026-12-26T06:55:55Z`；防抢注备用。已创建公开占位仓库 `https://github.com/outgist-dev/outgist`（仅 README，写明 `Reserved name; official project: https://github.com/outgist/outgist`；未推送代码）。
  - 状态：`outgist/outgist` 业务仓库已创建并推送 `main`；`origin` 指向 `https://github.com/outgist/outgist.git`（不含凭据）；推送后 `ci` workflow 已触发。
  - 包名占位（可选，防 npm / crates.io 抢注）：npm 包 `outgist`、crates.io crate `outgist` 截至 2026-12-26 空闲，可发 0.0.0 占位包。
- [ ] **录 GIF / 终端录屏**：README 第一屏建议放 10 秒演示（原始 2.1 MB → 摘要 4 KB → `recall` 取回）。当前 README 用的是真实文本输出，没有 GIF。
- [ ] **真实 MCP 客户端联调**：在 Claude Code / Codex 中手工跑一次 `run` → `recall` → `list_runs`。当前只有协议层自动化测试。
- [ ] **`--llm` 联调（可选）**：配置 `[llm] enabled=true` + `OUTGIST_LLM_API_KEY`，确认润色结果通过事实校验、失败时回退。当前只有编译与回退逻辑检查。
- [ ] **真实仓库 E2E**：在至少 3 个真实仓库跑 `outgist run -- pytest -q`、`go test ./...`、`git diff`，与 `docs/BENCHMARK.md` 的合成语料结果分开记录。若发现解析问题，补进 `bench/corpus.go` 或 `testdata/`。
- [ ] **可选改进（非阻塞）**：提升大输出吞吐（当前 ~21 MB/s，80 MB 触发 3 秒兜底）；降低峰值内存（33.7 MB → 目标 ≤25 MB）；`--exact-token` / `--json-path` / `--stdin`。

## 1. 版本与标签

- [ ] 确认 `internal/version/version.go` 中默认 `Version = "0.1.0"`，`CHANGELOG.md` 顶部有对应条目。
- [ ] 全量测试与门禁在干净工作区通过：
  ```bash
  gofmt -l .        # 应无输出
  go vet ./...
  go test ./...
  go run ./bench -check bench/baseline.json
  ```
- [ ] `git status` 干净；`.gitignore` 已排除 `bin/`、`.outgist-*`、`.tmp*`、`*.pprof`、`dist/`。
- [ ] 打标签并推送：
  ```bash
  git tag -a v0.1.0 -m "outgist v0.1.0"
  git push origin main --tags
  ```

## 2. Release 流水线

- [ ] 确认 GitHub 仓库已启用 Actions。`.github/workflows/release.yml` 会在 `v*` 标签上调用 goreleaser；`.goreleaser.yaml` 构建 `linux/darwin/windows × amd64/arm64` 六个目标（`CGO_ENABLED=0`，ldflags 注入版本/commit/日期），产出 `tar.gz`（Windows 为 `zip`）与 `checksums.txt`。
- [ ] 如 goreleaser 配置或 Go 版本变化，先在本地/CI 跑 `goreleaser release --snapshot --clean` 验证（需要安装 goreleaser v2）。
- [ ] 检查 Release 页面：六份归档 + `checksums.txt` 齐全；下载一个平台解压运行 `outgist --version` 与 `outgist doctor`。
- [ ] 检查 `install.sh` / `install.ps1` 的默认 `REPO`（`outgist/outgist`）与 Release 资产名一致（`outgist_<version>_<os>_<arch>.tar.gz|zip`）。

## 3. 发布后（人工）

- [ ] 更新 README 的 CI 徽章指向真实仓库地址。
- [ ] `go install github.com/outgist/outgist/cmd/outgist@latest` 验证可用。
- [ ] 通知渠道（设计稿建议，均可选）：Show HN（周二/周三美东上午）、V2EX 分享创造、r/LocalLLaMA、r/commandline、X thread、中文技术文章（"我怎么把 Agent 的上下文砍掉 90%"）。
- [ ] 在 README / 发布帖中如实引用数字与限制：合成语料、80 MB 触发兜底、内存 33.7 MB 等，避免把 94% 说成真实仓库的普遍结果。
