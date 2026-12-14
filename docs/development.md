> 面向本地开发，命令都在仓库根执行（PowerShell）。改后跑 `go run ./cmd/chiron-check doclinks`。

# 开发指南

## 1. 环境准备

| 依赖 | 版本 | 说明 |
|---|---|---|
| Go | **1.26.12** | 最低工具链，见 `go.mod` 头部注释；更旧工具链会构建出带已知 stdlib CVE 的二进制 |
| Node | ≥ 26 | 前端构建（与 `package.json` 的 `engines.node` 一致） |
| pnpm | 12 | 由 `package.json` 的 `packageManager` 固定 |
| wails3 | latest | `go install github.com/wailsapp/wails/v3/cmd/wails3@latest` |
| makensis | 可选 | 只有出安装包需要（`scoop install nsis`） |

`wails3` 内嵌 go-task，**不需要**另装 `task`。

## 2. 常用命令

```powershell
# 前端（改了 frontend-vue 就要跑）
cd frontend-vue
pnpm install --frozen-lockfile
pnpm run build            # 含 check:ui + vue-tsc 类型检查 + vite 打包
cd ..

# 同步前端产物到 go:embed 目录（cmd/chiron-desktop/dist，产物不入库）
wails3 task sync-assets

# 开发模式（前后端热更新）
wails3 task dev

# 构建
wails3 task build           # 调试构建
wails3 task build:release   # 发布构建

# 安装包（需要 PG/Redis 二进制，见下）
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
```

`-GoOnly` 构建**不含 Python 侧目录**的验证包（载荷只剩 `migrations / pg / redis / zcode-plugins`）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1 -GoOnly
```

PG 二进制来自 `embedded-postgres` 解包的 `pginstall`（含 `bin/share/lib`），不进仓库（`.gitignore` 已忽略 `/tmp/`）。

## 3. 只跑后端

```powershell
$env:POSTGRES_DSN  = 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable'
$env:REDIS_ADDR    = '127.0.0.1:6379'
$env:APP_SECRET    = '<至少 32 字符>'
$env:INTERNAL_TOKEN = '<随便一段>'
$env:PORT          = '18080'
go run ./cmd/chiron
```

连**空库**验证建库（`CHIRON_SQL_BOOTSTRAP` 默认开）：

```powershell
$env:CHIRON_MIGRATIONS_SQL_DIR = (Resolve-Path 'migrations\sql').Path
```

启动日志应为 `schema bootstrapped from static SQL` → `schema version verified` → `required tables verified`。

## 4. 提交前的检查

与 CI 同一套（见 [ci.md](ci.md)）：

```powershell
go build ./...
go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt
go run ./cmd/chiron-check encoding
go run ./cmd/chiron-check doclinks

```

格式只看 `chiron-check gofmt`：`core.autocrlf` 让工作区 `.go` 是 CRLF，直接 `gofmt -l internal cmd` 会把每个文件报成未格式化（实测 1081 个文件被点名，git 里却是干净的），`check_gofmt.py` 按 git blob（LF）校验；详见 [troubleshooting.md](troubleshooting.md) §6。写文件注意编码：合法 UTF-8、无 `U+FFFD`；BOM 只允许 `.ps1` / `.nsi`；**不要用 PowerShell 内联中文字面量写文件**，用 Python（`encoding='utf-8'`）或编辑器写。

## 5. 测试要点

- 多数单测不需要数据库；真库测试靠 `CHIRON_TEST_PG_DSN` 开启，未设置时 `t.Skip`（如 `internal/db` 的 `TestApplyStaticSQLOnRealDatabase`）。
- 全量跑要约 1–2 分钟，可分三次跑子集：`./internal/agent/...`、`./internal/api/...`、`./internal/shell/...`。
- 已知 flake（`internal/shell/stack` 的 `TestKillProcessTreeByPID`、`TestSchemaMismatchIsReportedButNotFatal`）与重跑策略见 [troubleshooting.md](troubleshooting.md) §7。

## 6. 前端约定

- 事件契约在 `frontend-vue/src/composables/useChatSse.ts` 与 `sseProjection.ts`；后端加新事件要同步两处，否则前端静默忽略。
- `pnpm run build` 会跑 `vue-tsc` 类型检查，类型错误直接失败，不要在构建里绕过。

## 7. 分支与提交

长期分支：`main`（发布线）、`faster`（开发线，本次迁移在此完成，已与 `main` 对齐）。提交信息与示例见 [contributing.md](contributing.md) §2。

## 8. 常见本地故障

见 [troubleshooting.md](troubleshooting.md)。
