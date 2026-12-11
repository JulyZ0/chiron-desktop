> 面向本地开发。所有命令都在仓库根执行（PowerShell）。
> 修改后请跑 `python scripts/check_doc_links.py`。

# 开发指南

## 1. 环境准备

| 依赖 | 版本 | 说明 |
|---|---|---|
| Go | **1.26.12** | 最低工具链，见 `go.mod` 头部注释。更旧的工具链会构建出带已知 stdlib CVE 的二进制 |
| Node | ≥ 26 | 前端构建（与 `package.json` 的 `engines.node` 一致） |
| pnpm | 12 | 由 `package.json` 的 `packageManager` 固定 |
| wails3 | latest | `go install github.com/wailsapp/wails/v3/cmd/wails3@latest` |
| makensis | 可选 | 只有出安装包需要（`scoop install nsis`） |

`wails3` 内嵌 go-task，**不需要**另装 `task` 二进制。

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

`-GoOnly` 会构建**不含任何 Python 侧目录**的验证包（载荷只剩
`migrations / pg / redis / zcode-plugins`）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1 -GoOnly
```

PG 二进制来源：`embedded-postgres` 包解包出来的 `pginstall`（含 `bin/share/lib`），
不进仓库（`.gitignore` 已忽略 `/tmp/`、`/desktop-local/bin/`）。

## 3. 只跑后端

不需要 Wails 壳时，直接跑独立网关：

```powershell
$env:POSTGRES_DSN  = 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable'
$env:REDIS_ADDR    = '127.0.0.1:6379'
$env:APP_SECRET    = '<至少 32 字符>'
$env:INTERNAL_TOKEN = '<随便一段>'
$env:PORT          = '18080'
go run ./cmd/chiron
```

想连一个**空的**数据库验证建库逻辑（`CHIRON_SQL_BOOTSTRAP` 默认开）：

```powershell
$env:CHIRON_MIGRATIONS_SQL_DIR = (Resolve-Path 'migrations\sql').Path
```

启动日志里应出现 `schema bootstrapped from static SQL` → `schema version verified` →
`required tables verified`。

## 4. 提交前的检查

```powershell
go build ./...
go vet ./...
go test ./internal/... ./cmd/... -count=1
python scripts/check_gofmt.py
python scripts/check_text_encoding.py
python scripts/check_doc_links.py
python scripts/check_doc_line_refs.py
```

**不要用 `gofmt -l internal cmd` 判断格式**：工作区是 CRLF（`core.autocrlf`），
gofmt 期望 LF，它会把每个 `.go` 都报成未格式化（实测 1081 个文件里会被点名一堆，
而在 git 里它们本来是干净的）。`check_gofmt.py` 用 git blob（LF）校验。

编辑器/脚本写文件时注意编码：

- 文本文件必须**合法 UTF-8**，且不能含替换字符 `U+FFFD`（那是曾经转错的痕迹）
- BOM 只允许在 `.ps1` / `.nsi`（PowerShell 与 NSIS 读中文需要）
- **不要用 PowerShell 内联中文字面量写文件**——控制台代码页会把中文变成
  "合法 UTF-8 的乱码"，提交钩子会拦下来。用 Python（`encoding='utf-8'`）或编辑器写。

## 5. 测试要点

- 大多数单测不需要数据库。需要真库的测试靠环境变量开启，未设置时 `t.Skip`：
  `CHIRON_TEST_PG_DSN`（例如 `internal/db` 的 `TestApplyStaticSQLOnRealDatabase`）。
- **已知 flake**：`internal/shell/stack` 的 `TestKillProcessTreeByPID`、
  `TestSchemaMismatchIsReportedButNotFatal` 在并行全量下偶发失败，单独跑稳定。
  遇到红先单独重跑确认。
- 提交前跑全量要慢一些（约 1–2 分钟），可以分三次跑子集：
  `./internal/agent/...`、`./internal/api/...`、`./internal/shell/...`。

## 6. 前端约定

- 事件契约在 `frontend-vue/src/composables/useChatSse.ts` 与 `sseProjection.ts`；
  后端加新事件要同步这两处，否则前端会静默忽略。
- `pnpm run build` 会跑 `vue-tsc` 类型检查，类型错误会直接失败——不要在构建里绕过它。

## 7. 分支与提交

当前仓库有两个长期分支：

| 分支 | 用途 |
|---|---|
| `main` | 发布线 |
| `faster` | 开发线（本次迁移在这里完成，已与 `main` 对齐） |

提交信息用 conventional commits，正文中文：

```
refactor(migration)!: 删除 python-engine，运行时全部由 Go 接管

- 逐条说明改了什么、为什么
- BREAKING CHANGE: 影响面
```

## 8. 常见本地故障

见 [troubleshooting.md](troubleshooting.md)。
