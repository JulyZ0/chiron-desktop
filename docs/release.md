> 发布流程与产物构成。CI 见 [ci.md](ci.md)。
> 修改后请跑 `go run ./cmd/chiron-check doclinks`。

# 发布

## 1. 版本号

两种形态并存，别混用：

| 形态 | 例子 | 用途 |
|---|---|---|
| 日期版本 | `2026.12.10` | 安装包文件名与 NSIS `APPVERSION` 的默认值（打包脚本不传 `-Version` 时取当天日期） |
| Git tag（语义化） | `v1.4.0` | 触发发布流水线的版本，也是 GitHub Release 的名字 |

发布时**两者要对齐**：tag 用 `vX.Y.Z`，安装包用 `-Version` 传同一个数字内核比较麻烦，
所以约定为——安装包沿用日期版本，Release 名与 tag 用语义化版本，Release 正文里写清
安装包的构建日期。这样既不破坏现有的"日期即版本"习惯，也让 tag 有次序。

## 2. 手工发布步骤

```powershell
# 1) 干净起点
git checkout main ; git pull
git status                     # 必须是干净的

# 2) 跑全量检查（见 development.md）
go build ./... ; go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt ; go run ./cmd/chiron-check encoding

# 3) 前端 + 发布构建
cd frontend-vue ; pnpm install --frozen-lockfile ; pnpm run build ; cd ..
wails3 task build:release

# 4) 安装包（需要 PG/Redis 二进制）
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1

# 5) 打 tag 并推送（触发 release.yml）
git tag -a v1.4.0 -m 'v1.4.0'
git push origin main --tags
```

推送 tag 后 `.github/workflows/release.yml` 会自动构建 exe、生成 Release、
上传资产。`runtime-assets` job 随后按 `scripts/runtimes/manifest.yaml` 下载
官方正式版运行时（Python / Node / JDK / Go / .NET / uv，以及 pnpm 组件），
生成 `runtimes/index.json`（含 sha256 与 size_bytes）并作为同一 Release 的附件上传。
默认开启；上游临时不可用时设仓库变量 `PUBLISH_RUNTIMES=false` 跳过。

## 3. 产物构成

| 产物 | 大小（实测） | 内容 |
|---|---|---|
| `chiron-desktop.exe`（发布构建） | — | Wails 壳 + `go:embed` 的前端 |
| `Chiron-Desktop-Setup-<版本>.exe` | 以实际构建为准 | 纯 Go 载荷，不含 Python 运行时与本地知识库服务 |
| `runtimes/index.json` | 几 KB | 运行时清单：版本、sha256、size_bytes、相对路径 |
| `runtimes/<kind>/*.zip` | 数十 MB/项 | Python / Node / JDK / Go / .NET / uv / pnpm 压缩包 |

安装包载荷（始终为纯 Go）：

```
migrations/   只含 sql/ 与 head.txt（26 个 .sql + head.txt），不含 Alembic 的 .py
pg/           内置 PostgreSQL 二进制（四件套 + share/lib）
redis/        redis-server.exe
zcode-plugins/ 插件
binaries.lock.json  随包 PG/Redis 的 SHA256 契约，启动前校验
```

**不含**：任何 Python 运行时、组件安装器与本地知识库服务；知识库检索改用外部 pageindex-service。

## 4. 发布前必查

| 检查 | 命令/位置 |
|---|---|
| 载荷里确实没有 Python 侧目录 | 打包脚本末尾会自检并打印 `-GoOnly 自检通过` |
| 空库能建起来 | 用空库启动，看日志 `schema bootstrapped from static SQL` → `required tables verified` |
| 核心接口可用 | `/health` 200、`/v1/kb` 200、`/v1/tools` 200、未实现路径 503 |
| 版本号一致 | Release 名 = tag；安装包文件名里的日期对应本次构建 |
| 运行时附件完整 | `runtimes/index.json` 每条都有 64 位 `sha256` 与非零 `size_bytes`；本地可跑 `go test ./cmd/runtime-index` |

## 5. 回滚

安装包没有自动降级逻辑。回滚 = 装回上一个版本的安装包，并**注意数据库**：

- 静态 SQL 只有 upgrade 方向，**没有 down**。新版本建过表之后回退到旧版本，
  旧版本可能不认识新表（一般无害：旧代码不会去读它）。
- 真要回到旧 schema，用还原前的备份（检查点/DB dump），不要指望 SQL 回滚。

## 6. 已知的发布限制（如实记录）

| 限制 | 说明 |
|---|---|
| 安装包无法在 CI 里产出 | 需要 PostgreSQL 二进制（约 53 MB）与 Redis 二进制，都不进仓库。`release.yml` 只产出 exe；安装包需在有资源的环境构建后手工上传 |
| 真实模型未验证 | 迁移期间没有可用的 provider endpoint/key，所以"多轮对话/审批/中断/steer 在真实模型下"的端到端没有实测过 |
| 知识库检索使用外部 pageindex-service | `-GoOnly` 包里不可用，属于设计取舍 |
| 追踪 service 名已改名 | 从 `python-engine` 改为 `chiron-desktop`；按 `service.name` 过滤的看板/告警需同步 |
