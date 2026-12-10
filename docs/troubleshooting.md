> 按"现象 → 原因 → 处理"组织。每条都来自实际踩过的坑，不是设想。
> 修改后请跑 `python scripts/check_doc_links.py`。

# 排障

## 1. 网关启动就退出：`PostgreSQL is required but unavailable`

```
FATAL: PostgreSQL is required but unavailable — refusing to start (check POSTGRES_DSN)
```

- **原因**：`POSTGRES_DSN` 连不上。日志里的 `dial tcp … actively refused it` 说明端口没在监听。
- **处理**：确认本地栈是否起来了（桌面端看 `runtime-state.json` 的 PG 端口），
  或手工指定一个可用 DSN。注意 DSN 的端口是**动态分配**的，不要硬编码 5432。

## 2. 启动成功但所有接口 503 / `schema_mismatch`

```
FATAL: refusing to start on mismatched schema … (serving /healthz diagnostics only)
```

- **原因**：数据库版本与本构建期望的不一致，或库是空的。
- **处理**：
  1. 确认 `CHIRON_SQL_BOOTSTRAP` 没有被设成 `0`；
  2. 确认 `migrations/sql/head.txt` 与 `migrations/sql/*.sql` 都在
     （打包漏带时会只剩 `migrations/` 空目录）；
  3. 看启动日志里有没有 `schema bootstrapped from static SQL`。
- **不要**用 `CHIRON_ALLOW_SCHEMA_DRIFT` 当常规解法——那只是"带着未知 schema 继续跑"，
  真正的问题会被推迟到某个具体查询上。

## 3. `503 engine_not_configured` / `503 engine_unreachable`

| 状态 | 含义 | 处理 |
|---|---|---|
| `engine_not_configured` | 没有配置引擎（`PYTHON_ENGINE_ADDRESS` 为空） | 这是**纯 Go 模式**的正常返回：该路径还没有本地实现。功能层面等价于"此版本未提供" |
| `engine_unreachable` | 配了地址但连不上 | 检查引擎是否在跑；或按纯 Go 模式使用 |

两者都**不是服务器故障**（不是 500）。前端据此可以给不同提示。

## 4. 本地栈起不来 / 走了 Python 引导器

- **现象**：日志出现 `内置 PG/Redis 缺失，回退 Python 引导器（已弃用路径）`；
  `Started.localStackPath` 为 `launcher`。
- **原因**：`<resources>/pg/bin` 四件套（`initdb`、`postgres`、`pg_ctl`、`pg_isready`）
  缺任意一个，或 `<resources>/redis/redis-server.exe` 不存在。
- **处理**：用完整安装包；或设置 `CHIRON_ALLOW_PY_LAUNCHER=0` 让它**直接报错**而不是静默回退
  （报错信息会点名缺哪个二进制）。
- **注意**：`-GoOnly` 包里没有 Python，回退路径必然失败——那种包必须走 native。

## 5. 知识库检索不可用

- **原因**：知识库检索依赖 `pageindex-service`（Python），而 `-GoOnly` 包不含 Python 运行时。
- **表现**：知识库能创建、能上传文档，但"建立索引/检索"不可用。
- **处理**：用完整包；或按需下载 `runtime-python`（见 [plans.md](plans.md) §5 依赖矩阵）。
  这是**有意的取舍**，不是缺陷。

## 6. `gofmt` 报一堆文件需要格式化

```
internal/agent/bestofn.go
internal/agent/boundedllm.go
…
```

- **原因**：工作区是 CRLF（`core.autocrlf`），gofmt 期望 LF。这些文件在 git 里是干净的。
- **处理**：用 `python scripts/check_gofmt.py`（按 git blob 校验）。
  真要就地格式化：`python scripts/check_gofmt.py --fix`（会把 CRLF 改成 LF）。

## 7. 提交被拦：`编码失败 / 非法 UTF-8 / BOM`

- **原因**：文件不是合法 UTF-8、含 `U+FFFD`，或非 `.ps1`/`.nsi` 文件带了 BOM。
- **典型来源**：用 PowerShell 内联中文字面量写文件——控制台代码页会写出
  "合法 UTF-8 的乱码"。
- **处理**：`python scripts/check_text_encoding.py` 定位问题文件，然后用 Python
  （`encoding='utf-8'`、必要时 `utf-8-sig` 只给 `.ps1`）或编辑器重写。

## 8. 全量测试偶发失败

- **已知 flake**：`internal/shell/stack` 的 `TestKillProcessTreeByPID`、
  `TestSchemaMismatchIsReportedButNotFatal`。并行全量下偶发，单独跑稳定。
- **处理**：先单独重跑确认；连续稳定通过就按 flake 处理，别去改被测逻辑。

## 9. 安装包打不出来

| 报错 | 原因 |
|---|---|
| `Redis 目录无效（需要 redis-server.exe）` | `desktop-local/bin/redis` 不存在 |
| `缺少资源：…python-engine` | 旧版本的脚本仍尝试同步已删除的目录——用当前脚本 |
| `-GoOnly 载荷里不该有 …` | 打包自检发现 Python 侧目录被重新加回了同步列表 |
| `makensis` 找不到 | `scoop install nsis` |

## 10. 崩溃与日志在哪

| 内容 | 位置 |
|---|---|
| 本地栈日志 | `<userData>/local/…`，以及 `runtime-state.json` 指向的端口 |
| 崩溃日志目录 | `CHIRON_CRASH_LOG_DIR`（未设则跟随数据目录） |
| 引擎 faulthandler（历史） | `engine-faulthandler.log`（仅引擎存在时） |
| 前端控制台 | WebView 开发者工具（`CHIRON_BROWSER_CDP_URL` 可接 CDP） |

## 11. 排查顺序建议

1. `/health`（200 说明进程活着；`schema_mismatch` 说明库没建好）
2. 启动日志里 `localStackPath`（native / launcher）
3. 具体接口的状态码：`401` 是鉴权、`503` 是依赖缺失、`500` 才是程序错误
4. 需要更细的日志时设 `LOG_LEVEL=debug`，**看完记得改回来**
