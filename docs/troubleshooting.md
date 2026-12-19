> 按"现象 → 原因 → 处理"组织，每条都来自实际踩过的坑。改后跑 `go run ./cmd/chiron-check doclinks`。
> 排查顺序：`/health`（200 说明进程活着，`schema_mismatch` 说明库没建好）→ 启动日志的 `localStackPath`（native / launcher）→ 状态码（`401` 鉴权、`503` 依赖缺失、`500` 才是程序错误）→ 要细节日志设 `LOG_LEVEL=debug`，看完改回来。

# 排障

## 1. 网关启动就退出：`PostgreSQL is required but unavailable`

```
FATAL: PostgreSQL is required but unavailable — refusing to start (check POSTGRES_DSN)
```

- **原因**：`POSTGRES_DSN` 连不上；`dial tcp … actively refused it` 说明端口没监听。
- **处理**：确认本地栈起来了（桌面端看 `runtime-state.json` 的 PG 端口），或手工指定可用 DSN；端口**动态分配**，别硬编码 5432。

## 2. 启动成功但所有接口 503 / `schema_mismatch`

```
FATAL: refusing to start on mismatched schema … (serving /healthz diagnostics only)
```

- **原因**：数据库版本与本构建期望不一致，或库是空的。
- **处理**：① `CHIRON_SQL_BOOTSTRAP` 没设成 `0`；② `migrations/sql/head.txt` 与 `migrations/sql/*.sql` 都在（打包漏带只剩空的 `migrations/`）；③ 日志有 `schema bootstrapped from static SQL`。
- **不要**用 `CHIRON_ALLOW_SCHEMA_DRIFT` 当常规解法：那是"带着未知 schema 继续跑"，问题会推迟到某个具体查询上。

## 3. `503 engine_not_configured` / `503 engine_unreachable`

| 状态 | 含义 | 处理 |
|---|---|---|
| `engine_not_configured` | 引擎未配置（`PYTHON_ENGINE_ADDRESS` 为空） | **纯 Go 模式**的正常返回：该路径还没本地实现，等价"此版本未提供" |
| `engine_unreachable` | 配了地址但连不上 | 确认引擎在跑；或按纯 Go 模式使用 |

两者都**不是服务器故障**（不是 500），前端据此给不同提示。

## 4. 本地栈起不来 / 走了 Python 引导器

- **现象**：日志出现 `内置 PG/Redis 缺失，回退 Python 引导器（已弃用路径）`，`Started.localStackPath` 为 `launcher`。
- **原因**：`<resources>/pg/bin` 四件套（`initdb`、`postgres`、`pg_ctl`、`pg_isready`）缺任一，或 `<resources>/redis/redis-server.exe` 不存在。
- **处理**：用完整安装包；或设 `CHIRON_ALLOW_PY_LAUNCHER=0` 让它**直接报错**（点名缺哪个二进制）。`-GoOnly` 包里没有 Python，回退必然失败。

## 5. 知识库检索不可用

检索改由外部 `pageindex-service` 提供：知识库能创建、能上传文档，但"建立索引/检索"不可用。用完整包，或按需下载 `runtime-python`（见 [roadmap.md](roadmap.md)）——**有意的取舍**。

## 6. 格式与编码问题

`gofmt` 报一堆文件要格式化（`internal/agent/bestofn.go`、`boundedllm.go` …）：工作区是 CRLF（`core.autocrlf`）、gofmt 期望 LF，这些文件在 git 里是干净的。用 `go run ./cmd/chiron-check gofmt`（先归一化再比较）；要就地格式化就对报错文件跑 `gofmt -w <文件>`。

提交被拦（`编码失败 / 非法 UTF-8 / BOM`）：文件非合法 UTF-8、含 `U+FFFD`，或非 `.ps1`/`.nsi` 带了 BOM；典型来源是用 PowerShell 内联中文字面量写文件（代码页写出"合法 UTF-8 的乱码"）。用 `go run ./cmd/chiron-check encoding` 定位，再用编辑器以 UTF-8（`.ps1`/`.nsi` 可带 BOM）重写。

## 7. 全量测试偶发失败

`internal/shell/stack` 的 `TestKillProcessTreeByPID`、`TestSchemaMismatchIsReportedButNotFatal` 并行全量下偶发（单跑稳定）：先单独重跑确认，稳定通过就按 flake 处理，别改被测逻辑。

## 8. 安装包打不出来

| 报错 | 原因 |
|---|---|
| `Redis 目录无效（需要 redis-server.exe）` | 未设 `CHIRON_REDIS_PACK_DIR` 或目录缺 `redis-server.exe` |
| 载荷里出现 Python 运行时目录 | 下载了旧安装包；当前包始终纯 Go |
| `-GoOnly 载荷里不该有 …` | 打包自检发现 Python 侧目录被加回同步列表 |
| `makensis` 找不到 | `scoop install nsis` |

## 9. 崩溃与日志在哪

| 内容 | 位置 |
|---|---|
| 本地栈日志 | `<userData>/local/…`，以及 `runtime-state.json` 指向的端口 |
| 崩溃日志目录 | `CHIRON_CRASH_LOG_DIR`（未设则跟随数据目录） |
| 引擎 faulthandler（历史） | `engine-faulthandler.log`（仅引擎存在时） |
| 前端控制台 | WebView 开发者工具（`CHIRON_BROWSER_CDP_URL` 可接 CDP） |
