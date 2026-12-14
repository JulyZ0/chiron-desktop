> 只列**有实际作用**且能从代码确认的项；默认值以代码为准，冲突时以代码为准并请提 issue。改后跑 `go run ./cmd/chiron-check doclinks`。

# 配置与环境变量

## 1. 必填、进程与数据

| 变量 | 默认 | 作用 |
|---|---|---|
| `APP_SECRET` | — | 加密与签名根密钥；少于 32 字符拒绝启动 |
| `POSTGRES_DSN` | — | PostgreSQL 连接串（主库；只读副本见下）；网关**必需**，连不上直接 `FATAL` 退出 |
| `INTERNAL_TOKEN` | — | 进程间/内部调用令牌；配置引擎地址时必须非空 |
| `PORT` | 由栈分配 | 网关监听端口（桌面端先挑空闲端口） |
| `LOG_LEVEL` | `info` | 日志级别 |
| `CHIRON_DATA_DIR` | 平台默认 | 数据根目录 |
| `CHIRON_DESKTOP_LOCAL_DATA_DIR` | 同上 | 桌面端本地栈数据目录 |
| `CHIRON_RESOURCES_DIR` | 由 exe 位置推导 | `resources/` 根（PG/Redis/migrations 在此） |
| `CHIRON_CUA_DRIVER` | 自动探测 | 桌面驱动 `cua-driver` 路径；不设则查 `resources/bin/cua-driver.exe`、PATH |
| `MIGRATIONS_DIR` | `<resources>/migrations/versions` | Alembic 修订目录（仅在存在时用于算 head） |
| `CONFIG_FILE` | — | 显式指定配置文件 |
| `POSTGRES_READ_DSNS` | — | 只读副本列表（配置后走 router） |
| `REDIS_ADDR` | — | Redis 地址 |
| `REDIS_MODE` | — | Redis 模式（单机/其他，见 `config` 包） |
| `REDIS_KEY_PREFIX` | — | 键前缀，多实例隔离 |
| `WORKER_ID` | — | 队列 worker 标识 |
| `CHIRON_GIT_BIN` | — | git 可执行文件（检查点 git 后端用） |

## 2. 建库与引擎

| 变量 | 默认 | 作用 |
|---|---|---|
| `CHIRON_SQL_BOOTSTRAP` | **开** | 启动期用 `migrations/sql/*.sql` 建/补 schema；`=0` 关闭 |
| `CHIRON_MIGRATIONS_SQL_DIR` | `<resources>/migrations/sql` | 静态 SQL 目录 |
| `CHIRON_ALLOW_NO_ENGINE` | 关 | `=1` 允许**完全没有** python engine 启动（纯 Go 模式）；引擎代理路径回 503 |
| `CHIRON_ALLOW_PY_LAUNCHER` | 开 | `=0` 禁止回退 Python 引导器（内置 PG/Redis 缺失时直接报错） |
| `PYTHON_ENGINE_ADDRESS` | 空 | 引擎地址（既有契约名，保留） |
| `CHIRON_GO_AGENT_LOOP` | **开** | 代理循环开关；`=0` 回退引擎路径（排查用） |
| `CHIRON_ENGINE_POOL_SIZE` | 1 | 引擎副本数（历史行为） |
| `CHIRON_ENGINE_IDLE_SECONDS` | 1800 | 引擎副本空闲回收秒数 |
| `LOCAL_BOOTSTRAP` | 关 | 本地引导模式开关 |

## 3. 模型、沙箱与其它

| 变量 | 默认 | 作用 |
|---|---|---|
| `LLM_PROVIDER` | — | 默认提供商 |
| `LLM_API_KEY` | — | 提供商密钥（通用键） |
| `CHIRON_API_KEY` | — | 同上（兼容名） |
| `CHIRON_DESKTOP_API_URL` / `CHIRON_GATEWAY_URL` | — | 远程网关地址（远程态） |
| `SANDBOX_BACKEND` | `local` | 沙箱后端；`=disabled` 退出远程执行 |
| `SANDBOX_ROOT` | — | 沙箱根目录 |
| `SANDBOX_ISOLATION_LEVEL` | — | 隔离等级 |
| `SANDBOX_ISOLATION_ALLOW_DOWNGRADE` | — | 允许隔离降级（打日志） |
| `SANDBOX_ALLOW_WRITE` | — | 额外可写目录（`;` 分隔）；low-IL 授权给受限令牌 SID，AppContainer 给容器 SID；系统目录/盘根被拒 |
| `SUBAGENT_SYNC_MAX_SECONDS` | 300 | 同步委派墙钟上限 |
| `SUBAGENT_SUSPEND_WAIT_SECONDS` | — | 挂起等待上限 |
| `CHIRON_CHECKPOINT_STATE_DIR` | — | 检查点 CAS 状态目录 |
| `OTEL_EXPORTER_OTLP_INSECURE` | — | OTLP 明文导出（仅本地调试） |
| `MEDIA_SIGN_SECRET` | — | 媒体资源签名密钥 |

不能猜的几条：

- 关建库的唯一正当理由是数据库账号**没有 DDL 权限**（如生产只读库）；否则空库启动只会变成 `schema mismatch`。
- 网络边界：`container` 的 AppContainer profile 不授予 `internetClient`，子进程默认禁网；`low_il` / `job` 不隔离网络，`sandbox.network` 标记 `not_enforced`。
- `computer_read` / `computer_act` 复用同一个 `cua-driver mcp` 进程（stdio JSON-RPC）：未装驱动返回 `{status:"unavailable", refusal:"computer.driver_missing"}`；空闲 5 分钟自动退出，Windows 上放进 Job Object；`computer_act` 按 write 审批并二次确认。
- `CHIRON_PYTHON`、`CHIRON_PAGEINDEX_PYTHON`、`CHIRON_UV_BIN`、`CHIRON_PIP_INDEX_URL` 已随 Python 运行时移除，不再读取；知识库检索改为可选外部服务（自部署 pageindex-service，设置里填端点）。

## 4. 完整清单怎么拿

枚举代码里**所有**读取的环境变量（共 78 个 `os.Getenv` 直接调用，加上若干 `const …Env = "…"` 常量）：

```powershell
# 直接调用
Select-String -Path (Get-ChildItem internal,cmd,config -Recurse -Include *.go |
  Where-Object { $_.Name -notmatch '_test\.go$' }) -Pattern 'os\.Getenv\("([A-Z0-9_]+)"\)' -AllMatches |
  ForEach-Object { $_.Matches } | ForEach-Object { $_.Groups[1].Value } | Sort-Object -Unique

# 常量形式（功能开关多在这里）
Select-String -Path (Get-ChildItem internal -Recurse -Include *.go |
  Where-Object { $_.Name -notmatch '_test\.go$' }) -Pattern '(Env|EnvName)\s*=\s*"([A-Z_]+)"' |
  ForEach-Object { $_.Line.Trim() } | Sort-Object -Unique
```

补齐变量含义与默认值时去它被读取的代码确认——**不要按变量名猜**。
