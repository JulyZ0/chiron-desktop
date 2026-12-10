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
| Go 版本 | `go.mod` 要求 `go 1.26.6`。runner 上若还没有这个工具链，`setup-go` 会失败并明确报错——这是**故意的**：用更旧的工具链会构建出带已知 stdlib CVE 的二进制（见 `go.mod` 头部注释）。 |
| 前端包管理器 | 仓库只有 `pnpm-lock.yaml`，没有 `package-lock.json`。`package.json` 里的 `build` 脚本内部用 `npm run check:ui`，在 pnpm 环境下等价可用。 |
| 需要 PG/Redis 的测试 | `internal/db` 的真库测试（`CHIRON_TEST_PG_DSN`）默认 skip；CI 不提供数据库，因此这些测试在 CI 里不执行。要覆盖需在 CI 加 service container。 |
| 既存 flake | `internal/shell/stack` 的 `TestKillProcessTreeByPID`、`TestSchemaMismatchIsReportedButNotFatal` 在并行全量下偶发失败（单独跑稳定）。CI 若因此红，先重跑确认是否 flake。 |
| **CRLF 与 gofmt** | 仓库用 `core.autocrlf`，Windows 工作区的 `.go` 是 CRLF，而 `gofmt` 期望 LF。直接 `gofmt -l internal cmd` 会把**每个**文件都报成"需要格式化"（实测 3 个文件的内容在 git 里本来是干净的）。所以格式检查走 `scripts/check_gofmt.py`：把 git blob 导出到临时目录再校验。CI 里也额外把 `core.autocrlf` 设为 false 作双保险。 |
| 文本编码 | `.gitignore`、`Taskfile.yml` 曾被脚本写成"合法 UTF-8 的乱码"或带 BOM，被提交钩子拦下。`check_text_encoding.py` 扫描全仓：合法 UTF-8、无 U+FFFD、BOM 只允许在 `.ps1` / `.nsi`。 |
