> 发布流程与产物构成。CI 见 [ci.md](ci.md)。改后跑 `go run ./cmd/chiron-check doclinks`。

# 发布

## 1. 版本号

**唯一事实来源是 git tag**，且必须是严格语义化版本：`vX.Y.Z`（可带预发布后缀，如 `v0.2.0-rc.1`）。
数字段**不允许前导零**——`V0.261214.03` 这类日期式 tag 不再接受，只作历史（`git describe` 仍认得）。

其余位置全部由 tag 派生，**不要手工维护**：

| 位置 | 由谁写 | 取值 |
|---|---|---|
| `frontend-vue/package.json` 的 `version` | 发布流水线 `scripts/set-package-version.mjs` | tag 去掉 `v`，如 `0.2.0` |
| 二进制 `internal/version.Version` | Taskfile `-X` ← `chiron-check version` ← `CHIRON_VERSION` | 同上 |
| 安装包文件名 / NSIS `APPVERSION` | `package-windows.ps1 -Version`（流水线传 tag 版本） | 同上 |
| Release 名 | tag | `v0.2.0` |

- 仓库里的 `package.json` 固定写 `0.0.0`：那是"未发布"占位，发布时被注入覆盖（只改一行）。
- 本地想固定版本构建：`$env:CHIRON_VERSION = '0.2.0'`，优先于 `git describe`。
- 工作区不干净时 `chiron-check version` 会带 `-dirty`，流水线的「拒绝脏版本发布」会拦下——所以注入步骤必须排在那道门禁之后。

## 2. 手工发布步骤

```powershell
# 1) 干净起点
git checkout main ; git pull
git status                     # 必须是干净的

# 2) 跑全量检查（见 development.md §4）
go build ./... ; go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt ; go run ./cmd/chiron-check encoding

# 3) 前端 + 发布构建（版本号由流水线注入；本地构建先设 CHIRON_VERSION）
cd frontend-vue ; pnpm install --frozen-lockfile ; pnpm run build ; cd ..
wails3 task build:release

# 4) 安装包（需要 PG/Redis 二进制；-Version 即 tag 版本）
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1 -Version $env:CHIRON_VERSION

# 5) 打 tag 并推送（触发 release.yml；tag 必须是严格 semver）
git tag -a v0.2.0 -m 'v0.2.0'
git push origin main --tags
```

推送 tag 后 `.github/workflows/release.yml` 自动构建 exe 与安装包、生成 Release 并上传资产。同一 job 内按 `scripts/runtimes/manifest.yaml` 下载官方正式版运行时（Python / Node / JDK / Go / .NET / uv 与 pnpm 组件），生成 `runtimes/index.json`（含 sha256 与 size_bytes），一份产物同时供安装包内置清单与 Release 附件——运行时只下载一次；默认开启，上游临时不可用时设仓库变量 `PUBLISH_RUNTIMES=false` 跳过。

依赖下载走 `actions/cache`（未命中才联网；脚本校验目录完整性，缓存残缺会重下）：`tmp/web-deps/{pg,redis,rg,scoop}` 取 `fetch-web-deps.ps1` 哈希，`dist/runtime-assets` 取 `scripts/runtimes/manifest.yaml` 哈希，`~/go/bin/wails3.exe` 取 `go.mod` 哈希（CLI 与库版本一致）。

## 3. 产物构成

| 产物 | 大小（实测） | 内容 |
|---|---|---|
| `chiron-desktop.exe`（发布构建） | — | Wails 壳 + `go:embed` 的前端 |
| `Chiron-Desktop-Setup-<版本>.exe` | 以实际构建为准 | 纯 Go 载荷，不含 Python 运行时与本地知识库服务 |
| `runtimes/index.json` | 几 KB | 运行时清单：版本、sha256、size_bytes、相对路径 |
| `runtimes/<kind>/*.zip` | 数十 MB/项 | Python / Node / JDK / Go / .NET / uv / pnpm 压缩包 |

安装包载荷（始终纯 Go）：

```
migrations/   只含 sql/ 与 head.txt（26 个 .sql + head.txt），不含 Alembic 的 .py
pg/           内置 PostgreSQL 二进制（四件套 + share/lib）
redis/        redis-server.exe
zcode-plugins/ 插件
binaries.lock.json  随包 PG/Redis 的 SHA256 契约，启动前校验
```

**不含**任何 Python 运行时、组件安装器与本地知识库服务；知识库检索改用外部 pageindex-service。

## 4. 发布前必查

- **载荷无 Python 侧目录**：打包脚本末尾自检并打印 `-GoOnly 自检通过`。
- **空库能建起来**：空库启动日志为 `schema bootstrapped from static SQL` → `required tables verified`。
- **核心接口可用**：`/health`、`/v1/kb`、`/v1/tools` 均 200，未实现路径 503。
- **版本号一致**：Release 名 = tag；安装包文件名日期对应本次构建。
- **运行时附件完整**：`runtimes/index.json` 每条都有 64 位 `sha256` 与非零 `size_bytes`；本地可跑 `go test ./cmd/runtime-index`。

## 5. 回滚

安装包没有自动降级：回滚 = 装回上一版本，并**注意数据库**——静态 SQL 只有 upgrade、**没有 down**，新版本建过表后回退，旧版本可能不认识新表（一般无害，旧代码不读它）。要回旧 schema 用还原前的备份（检查点/DB dump），别指望 SQL 回滚。

## 6. 已知的发布限制（如实记录）

- **安装包依赖 CI 下载的二进制**：PostgreSQL / Redis / ripgrep / Scoop 资源不进仓库，由 `fetch-web-deps.ps1` 下载，缓存未命中时首次构建多花几分钟。
- **真实模型未验证**：迁移期间没有可用的 provider endpoint/key，"多轮对话/审批/中断/steer 在真实模型下"没实测过。
- **知识库检索用外部 pageindex-service**：`-GoOnly` 包里不可用，属设计取舍。
- **追踪 service 名已改名**：`python-engine` → `chiron-desktop`，按 `service.name` 过滤的看板/告警需同步。
