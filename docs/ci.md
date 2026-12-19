> 人工维护；CI 会校验其中的相对链接与行号引用。改后跑 `go run ./cmd/chiron-check doclinks`。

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
| Go | `go.mod` 的 1.26.12 | `go-version-file: go.mod`，升级就改 go.mod |
| Node | **26**（LTS） | `frontend-vue/.nvmrc` + `package.json` 的 `engines.node` + workflow 的 `node-version`，三处必须一致 |
| pnpm | **12.29.0** | `package.json` 的 `packageManager`（corepack 按它切版本），workflow 写 `version: 12` |
| Python | **3.14** | workflow 的 `python-version` |
| Actions | 全部当前 major | `checkout@v7`、`setup-go@v7`、`setup-node@v7`、`setup-python@v7`、`upload-artifact@v7`、`pnpm/action-setup@v6`、`action-gh-release@v3` |

两处版本联动：`packageManager` 要求 lockfile 记录 `packageManagerDependencies`，加该字段必须重生成 lockfile（`pnpm install --lockfile-only`），否则 `--frozen-lockfile` 报 `ERR_PNPM_FROZEN_LOCKFILE_WITH_OUTDATED_LOCKFILE`；`engines.node` 是硬门槛，写 `>=26` 后 node 22/24 上 `pnpm install` 直接失败（切版本用 `nvm use` 读 `.nvmrc`，或 `corepack use pnpm@12`）。

## 本地跑通全流程

`scripts/ci_local.ps1` 按 workflow 的**同一步骤顺序**本地执行，不用等远端日志：

```powershell
powershell -NoProfile -File scripts/ci_local.ps1               # 全部四组
powershell -NoProfile -File scripts/ci_local.ps1 -Only go,docs # 只跑指定组
powershell -NoProfile -File scripts/ci_local.ps1 -SkipWails    # 跳过最慢的构建
```

分组：`go`（build/vet/test/gofmt/lint）、`frontend`（install/build/test）、`docs`（五个检查脚本）、`runtime`（`go test ./cmd/runtime-index`：清单解析、tar.gz→zip、sha256/index 生成与缺 entry 负向用例，不联网）、`wails`（embed 占位 → sync-assets → `wails3 build:release`）。它优先用 `tmp/toolchain/` 下按 CI 版本备好的 node/pnpm（见 `tmp/setup_node26.py`），找不到退回系统版本并提示"可能与 CI 不一致"。

- **前端暂无测试文件**：`test` 脚本是 `vitest run --passWithNoTests`，"暂无测试"不算失败。
- **Go 用 windows runner**：本地栈（PG/Redis 启停、`KillProcessTreeByPID` 进程树）是 Windows 语义，Linux 上跑不出等价结论，代价是 CI 慢。
- **docs job 不 gate `check_comment_hygiene.py`**：它当前有既存 error（注释分隔线），作硬门槛会掩盖新增问题，现在只打印。

## `wails-build.yml` — 手动构建（`workflow_dispatch`）

Windows runner 装 `wails3`，跑 `wails3 task build:release`，上传 `cmd/chiron-desktop/bin/chiron-desktop.exe` 作为 artifact。**不产出安装包**：需要 `PostgreSQL`（约 53 MB）与 `Redis` 二进制（都不进仓库，见 `.gitignore` 的 `/tmp/`），得在带资源的环境里跑：

```powershell
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
```

纯 Go 验证包（不含 Python 侧目录）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1 -GoOnly
```

## 本地等价命令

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
go run ./cmd/chiron-check doclinks


go run ./cmd/chiron-check pyrefs
```

Taskfile 入口：`wails3 task build` / `build:release` / `package` / `refs:python` / `refs:python-check` / `refs:python-checklist`。

## 已知约束

- **Go 版本**：`go.mod` 要求 `go 1.26.12`；runner 缺该工具链时 `setup-go` 明确报错——**故意的**，更旧工具链会构建出带已知 stdlib CVE 的二进制（见 `go.mod` 头部注释）。
- **前端包管理器**：只有 `pnpm-lock.yaml`，没有 `package-lock.json`；`build` 内部用 `npm run check:ui`，pnpm 下等价可用。
- **需要 PG/Redis 的测试**：`internal/db` 真库测试（`CHIRON_TEST_PG_DSN`）默认 skip，CI 无数据库，要覆盖需加 service container。
- **CRLF、flaky 与编码**：`core.autocrlf` 让工作区 `.go` 是 CRLF，直连 `gofmt -l internal cmd` 会全报告警，故走 `scripts/check_gofmt.py`（按 git blob 校验），CI 另把 `core.autocrlf` 设为 false；`internal/shell/stack` 的两个 ProcessTree/schema 测试并行偶发（`TestKillProcessTreeByPID`、`TestSchemaMismatchIsReportedButNotFatal`）；`check_text_encoding.py` 扫全仓（合法 UTF-8、无 U+FFFD、BOM 只允许 `.ps1` / `.nsi`）。以上细节见 [troubleshooting.md](troubleshooting.md) §6、§7。
