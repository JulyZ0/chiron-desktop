> 本文件由人工维护，CI 会校验其中的相对链接与行号引用。
> 修改后请跑：`python scripts/check_doc_links.py` 与 `python scripts/check_doc_line_refs.py`。

# CI/CD

两条流水线，都用 GitHub Actions。

## `ci.yml` — 质量门禁（push 到 main / 所有 PR）

| Job | Runner | 内容 |
|---|---|---|
| `go` | `windows-latest` | `go build ./...`、`go vet ./...`、`go test ./internal/... ./cmd/...`、`gofmt`（按 git blob 校验）、`golangci-lint`（unused） |
| `frontend` | `ubuntu-latest` | `pnpm install --frozen-lockfile`、`pnpm run build`（含 `vue-tsc`）、`pnpm run test`（vitest） |
| `docs` | `ubuntu-latest` | `check_doc_links.py`、`check_doc_line_refs.py`、`check_comment_hygiene.py`、`check_text_encoding.py`、`inventory_python_engine_refs.py --check` |

## 工具链版本（2026-12-11 对齐到各上游最高可用版本）

| 组件 | 版本 | 谁决定 |
|---|---|---|
| Go | `go.mod` 里的 1.26.12 | `go-version-file: go.mod`，升级 Go 就改 go.mod |
| Node | **26**（LTS） | `frontend-vue/.nvmrc` + `package.json` 的 `engines.node` + workflow 的 `node-version`，三处必须一致 |
| pnpm | **12.29.0** | `package.json` 的 `packageManager`（corepack 按它切版本），workflow 里写 `version: 12` |
| Python | **3.14** | workflow 的 `python-version` |
| Actions | 全部当前 major | `checkout@v7`、`setup-go@v7`、`setup-node@v7`、`setup-python@v7`、`upload-artifact@v7`、`pnpm/action-setup@v6`、`action-gh-release@v3` |

两处容易踩的版本联动：

1. **`packageManager` 会让 pnpm 要求 lockfile 记录 `packageManagerDependencies`**。
   加了这个字段后必须重新生成 lockfile（`pnpm install --lockfile-only`），
   否则 `--frozen-lockfile` 报 `ERR_PNPM_FROZEN_LOCKFILE_WITH_OUTDATED_LOCKFILE`。
2. **`engines.node` 是硬门槛**：写 `>=26` 后，node 22/24 的机器上 `pnpm install`
   会直接失败。本地切版本用 `nvm use`（读 `.nvmrc`），或 `corepack use pnpm@12`。

## 本地跑通全流程

推到远端等 CI 一轮要几分钟，失败点还藏在日志里。`scripts/ci_local.ps1`
按 workflow 的**同一步骤顺序**在本地执行：

```powershell
powershell -NoProfile -File scripts/ci_local.ps1               # 全部四组
powershell -NoProfile -File scripts/ci_local.ps1 -Only go,docs # 只跑指定组
powershell -NoProfile -File scripts/ci_local.ps1 -SkipWails    # 跳过最慢的构建
```

分组：`go`（build/vet/test/gofmt/lint）、`frontend`（install/build/test）、
`docs`（五个检查脚本）、`wails`（embed 占位 → sync-assets → `wails3 build:release`）、
`runtime`（用假文件验证 `runtime-assets` job 的 index 生成与完整性校验，含负向验证）。

它会优先使用 `tmp/toolchain/` 下按 CI 版本准备好的 node/pnpm（见
`tmp/setup_node26.py`）；找不到就退回系统版本，并在开头提示"可能与 CI 不一致"。

**前端目前没有测试文件**，所以 `test` 脚本是 `vitest run --passWithNoTests`：
保留测试入口，将来加用例就能跑，但"暂无测试"不算失败。

**为什么 Go 用 windows runner**：本仓库的本地栈（PG/Redis 启停、
`KillProcessTreeByPID` 之类的进程树逻辑）是 Windows 语义，Linux 上跑不出等价结论。
代价是 CI 慢一些。

**为什么 docs job 不 gate `check_comment_hygiene.py`**：它当前有既存 error
（注释分隔线），作为硬门槛会掩盖新增问题。现在只打印，等债务清理完再收紧。

## `wails-build.yml` — 手动构建（`workflow_dispatch`）

Windows runner 上装 `wails3`，跑 `wails3 task build:release`，上传
`cmd/chiron-desktop/bin/chiron-desktop.exe` 作为 artifact。

**不产出安装包**：安装包需要 `PostgreSQL` 二进制（约 53 MB）与 `Redis` 二进制，
两者都不进仓库（见 `.gitignore` 的 `/tmp/`、`/desktop-local/bin/`）。
要出包得在带这些资源的环境里跑：

```powershell
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
```

纯 Go 验证包（不含任何 Python 侧目录）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1 -GoOnly
```

## 本地等价命令

CI 里跑的东西在本地都能跑，用同一组命令：

```powershell
# Go
go build ./...
go vet ./...
go test ./internal/... ./cmd/... -count=1
gofmt -l internal cmd                      # 必须为空
golangci-lint run --no-config --default=none --enable=unused ./internal/... ./cmd/...

# 前端
cd frontend-vue
pnpm install --frozen-lockfile
pnpm run build
pnpm run test

# 文档
python scripts/check_doc_links.py
python scripts/check_doc_line_refs.py
python scripts/check_comment_hygiene.py
python scripts/inventory_python_engine_refs.py --check
```

Taskfile 里也有对应入口：`wails3 task build` / `build:release` / `package` /
`refs:python` / `refs:python-check` / `refs:python-checklist`。

## 已知约束

| 约束 | 说明 |
|---|---|
| Go 版本 | `go.mod` 要求 `go 1.26.12`。runner 上若还没有这个工具链，`setup-go` 会失败并明确报错——这是**故意的**：用更旧的工具链会构建出带已知 stdlib CVE 的二进制（见 `go.mod` 头部注释）。 |
| 前端包管理器 | 仓库只有 `pnpm-lock.yaml`，没有 `package-lock.json`。`package.json` 里的 `build` 脚本内部用 `npm run check:ui`，在 pnpm 环境下等价可用。 |
| 需要 PG/Redis 的测试 | `internal/db` 的真库测试（`CHIRON_TEST_PG_DSN`）默认 skip；CI 不提供数据库，因此这些测试在 CI 里不执行。要覆盖需在 CI 加 service container。 |
| 既存 flake | `internal/shell/stack` 的 `TestKillProcessTreeByPID`、`TestSchemaMismatchIsReportedButNotFatal` 在并行全量下偶发失败（单独跑稳定）。CI 若因此红，先重跑确认是否 flake。 |
| **CRLF 与 gofmt** | 仓库用 `core.autocrlf`，Windows 工作区的 `.go` 是 CRLF，而 `gofmt` 期望 LF。直接 `gofmt -l internal cmd` 会把**每个**文件都报成"需要格式化"（实测 3 个文件的内容在 git 里本来是干净的）。所以格式检查走 `scripts/check_gofmt.py`：把 git blob 导出到临时目录再校验。CI 里也额外把 `core.autocrlf` 设为 false 作双保险。 |
| 文本编码 | `.gitignore`、`Taskfile.yml` 曾被脚本写成"合法 UTF-8 的乱码"或带 BOM，被提交钩子拦下。`check_text_encoding.py` 扫描全仓：合法 UTF-8、无 U+FFFD、BOM 只允许在 `.ps1` / `.nsi`。 |
