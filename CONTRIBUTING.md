# 贡献指南

面向本仓库开发者的补充说明：开发态登录、关键配置、常用命令、注释与迁移约定。
启动步骤、前置依赖与目录结构见根 [README.md](README.md)。

## 开发环境登录标志位

根因：浏览器直连 `vite`（`:5173`）时没有 Electron preload，`resolveDeviceMode()` 只能判成 `cloud`；而 cloud 模式的 `isAuthenticated` 要求 `user` 非空，401 拦截器还会清登录态并跳回首页——所以页面根本进不去。

**开启方式（任选其一）**
```
http://localhost:5173/?devAuthBypass=1     # URL 参数，写入 localStorage 持久生效
VITE_DEV_AUTH_BYPASS=1                     # 环境变量
localStorage.setItem('chiron.dev.auth-bypass', '1')
```
**撤销**：`?devAuthBypass=0`，或控制台 `__chironDisableAuthBypass()` 后刷新。

## 关键配置

| 变量 | 说明 |
|---|---|
| `APP_SECRET` | **必须**：部署级主密钥（≥32 字符）。派生 `JWT_SECRET`/`INTERNAL_TOKEN`，并加密后台敏感配置 |
| `POSTGRES_DSN`、`REDIS_ADDR`（引擎用 `REDIS_URL`） | 基础设施连接串 |
| `SANDBOX_BACKEND` | `service`（默认，下沉独立容器）或 `local`（进程内，仅本机开发） |
| `DEGRADED_MODE` | 默认 `false`：Redis 不可用时网关与引擎**拒绝启动**；仅本机开发设 `true` |
| `TURN_RETENTION_DAYS` | 回合表保留天数（默认 90），防长期运行表膨胀 |
| `TASK_IDEMPOTENCY_RETENTION_DAYS` | 幂等键保留天数（默认 30） |
| `ALLOW_SCHEMA_DRIFT` | 默认 `false`：启动时校验数据库迁移版本，不一致**拒绝启动** |

## 常用命令

```bash
go build -mod=mod ./...                   # Go 编译（-mod=mod：排除 vendor/ 参考源码目录）
go test -mod=mod ./...                    # Go 测试
python -m pytest python-engine/tests -q   # 引擎测试
python -m pip install -r requirements-migrate.txt   # 迁移依赖（仅迁移需要）
python -m alembic upgrade head            # 迁移到最新
python -m alembic heads                   # 迁移链检查（应只有一个 head）
make build                                # 见 Makefile（fmt/lint/test/build）
make check                                # 提交前快检：Go build/vet + 文档守卫
make check-all                            # 全量：再加 Python(pytest/ruff/mypy) 与前端(build/test)
```

> **`go` 命令请保留 `-mod=mod`**：本地若放了 `vendor/` 参考源码（不含 `vendor/modules.txt`），
> Go 只要看到 `vendor/` 就按 vendor 模式做一致性检查并报 `inconsistent vendoring`。
> `run.py`、`Makefile`、`Dockerfile` 已在编译入口显式排除该目录。

## 前端 i18n

源语言 `zh-CN`，支持 `zh-CN` / `en-US` / `ar`（RTL）；语言清单唯一来源是
`frontend-vue/src/i18n/languages.ts`。新增文案先写 `src/locales/zh-CN/`，再补其它语言；
不得硬编码中文 UI 文案 —— `pnpm run check:ui` 的 `check-i18n` 会拦截。

## 代码注释

注释解释**为什么**，不复述代码做了什么。提交前自查四条：

1. 只写代码本身看不出的信息：取舍、约束、踩过的坑、失败模式；
2. 不复述类型签名与控制流；同一个理由只写一处，别在调用方再抄一遍；
3. **引用必须能落地**：不引已删除的文档或章节号；要指向实现就写当前模块路径；
4. 不保留注释掉的代码、无主 TODO/FIXME、分隔装饰线。

`make docs-check` 中的 `scripts/check_comment_refs.py` 校验注释里的文档引用与章节号；
`scripts/check_comment_hygiene.py` 校验本次改动新增行的注释卫生。

## 文档

| 想知道 | 去哪 |
|---|---|
| 启动步骤、目录结构、部署入口 | [README.md](README.md) |
| 本地模式的完整契约（运行模式、preload 暴露面、本地身份、数据隔离、组件、推理代理、用量） | [本地模式契约](docs/desktop-local/contracts.md) |
| 接下来的开发任务与验收判据 | [开发计划](docs/plan.md) |
| 团队 Web 部署 / 备份恢复 / 升级回滚 / 告警 / 故障处置 | [运维手册](docs/ops-runbook.md) |

## 数据库迁移

**应用不自行迁移**（网关启动只做只读的 schema 版本校验）。迁移是发布流程的一次性步骤：

```bash
python -m pip install -r requirements-migrate.txt
DATABASE_DSN='postgresql://user:pwd@host:5432/db' \
  python -m alembic -c alembic.ini upgrade head        # 在线迁移
python -m alembic -c alembic.ini upgrade head --sql > upgrade.sql   # 离线：生成 DDL 供审阅
```

- **单一权威基线**：`migrations/versions/` 只有一个基线，全新库 `alembic upgrade head` 即为终态；
- **应用侧不写 DDL**：Go 的 `EnsureTables` 与 Python 的建表逻辑改为**只读校验**，缺失时明确报错并提示跑迁移；
- **升级既有库**：表已齐全的环境执行 `alembic stamp head`（只改版本号、不重放 DDL）；
- 迁移链必须**单一 head**（分叉会导致启动校验失败）。


