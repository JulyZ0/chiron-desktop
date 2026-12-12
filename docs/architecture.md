> 本文件描述**当前实现**，不是设想。每条都对应仓库里的代码；不确定的地方会明说。
> 修改后请跑 `python scripts/check_doc_links.py`。

# 架构

## 1. 进程模型

```
chiron-desktop.exe   （Wails v3 壳，单进程）
├── WebView（内嵌前端，go:embed 的 dist）
├── 本地栈（Go 直接 exec）
│   ├── resources/pg/bin/{initdb,postgres,pg_ctl,pg_isready}.exe
│   └── resources/redis/redis-server.exe
└── HTTP 网关（同一进程内，handler 树只构建一次）
    ├── 498 条路由，本地态与远程态共享同一实例
    ├── 建库：migrations/sql/*.sql（Go 执行）
    └── 代理路径：本地没实现的走 python engine，未配置时回 503
```

要点：

- **不再有 Python 运行时**。`resources/` 里没有 `python-runtime` / `uv` / `python-engine`。
- **桌面端不 spawn 网关子进程**：`StartLocalBackend` 以 `SkipGateway: true` 启动本地栈，
  端口留给进程内的 `gatewayboot.Build` 使用。独立进程形态见 `cmd/chiron`（`chiron-gateway`）。
- **单进程的好处**：`RunRegistry`、事件总线（`broadcast.Hub`）、运行期状态都在同一内存里，
  不需要跨进程协议；代价是 Wails 崩溃会带走全部。

## 2. 包依赖方向（约束，不是建议）

```
cmd/*                    → 可依赖任意 internal 包
internal/api             → llm, gateway, providers, context, tools, agent, db, ...
internal/llm             → gateway, providers, context, tools     （组装/适配层）
internal/providers       → gateway
internal/agent           → tools（仅 Executor 接口）, gateway（仅类型）
internal/gateway         → 无 internal 依赖（纯协议类型）
```

两条硬规则：

1. **`internal/agent` 不 import `internal/api`**。代理循环是纯逻辑，可被任何入口复用；
   它通过小接口（`ChatTurnFunc` / `ToolRunner` / `Compactor` / `CheckpointHook`）拿能力，
   具体实现由 `internal/llm` 注入。
2. **`internal/providers` 不 import `internal/agent`**。提供商只需知道 `gateway`
   的请求/响应类型。

违反这两条会形成 import 环——`go build` 会直接拒绝，不会静默通过。

## 3. 一次对话的路径

```
前端（useChatSse / sseProjection）
  │  POST /v1/agent/submit
  ▼
internal/api.SubmitHandler.HandleSubmit
  │  加载历史、配置、goal
  ├─ TryLocalTurn(...)                      ← Go 代理循环（默认路径）
  │   ├─ localChatCaller  → llm.BuildFromEnv（编排器，缓存一次）
  │   ├─ agent.RunLoop(ctx, chat, runner, LoopOptions{...})
  │   │   ├─ OnTurn → 发 text/thinking 事件
  │   │   ├─ ApprovalGate → 破坏性工具需审批（runregistry 等回答）
  │   │   ├─ Compactor → 超阈值压缩上下文（发 compaction 事件）
  │   │   ├─ Checkpoints → 破坏性工具前拍快照（pre_tool）
  │   │   └─ ToolRunner → llm.DelegatingToolRunner（task → 子代理；其余 → tools.Executor）
  │   └─ 目标评估 agentgoal.Evaluate → completion 事件
  └─ 返回 nil → 回退引擎路径（RunSSE 转发 /v1/agent/submit）
```

`TryLocalTurn` 返回 `nil` 的三种情况：开关关闭、没有编排器、运行期失败。
失败时已经把 `done(failed)` 与错误落库，不会让前端悬着。

## 4. 本地栈（PG / Redis）

`internal/shell/stack` 是唯一入口，两条实现：

| 路径 | 触发条件 | 行为 |
|---|---|---|
| `native` | `<resources>/pg/bin` 四件套 + `<resources>/redis/redis-server.exe` 都在 | Go 直接 `initdb` → 启动 `postgres` → 启动 `redis-server`，端口动态分配 |
| `launcher` | 上述缺失，且 `CHIRON_ALLOW_PY_LAUNCHER` 未设为 0 | 回退 Python 引导器（`desktop-local/app/launcher.py`），**打 WARN** |

实际走了哪条路由 `Started.localStackPath` 暴露（`native` / `launcher`），便于排查
"为什么这次慢/为什么知识库不可用"。

数据目录：

```
<userData>/local/pg          PostgreSQL 数据目录
<userData>/local/redis       Redis 数据目录
<userData>/local/runtime     运行时（历史遗留，Go 侧不再写入）
<userData>/runtime-state.json 端口与实例信息（沿用原格式，前端读它）
```

PG 以 `-A trust` + `listen_addresses=127.0.0.1` 启动：**只对 loopback 生效**。
两者必须成对出现，改一个就是安全漏洞。

## 5. 建库

`migrations/sql/0001..0026.sql` + `head.txt` 是**唯一执行入口**（不再依赖 Alembic）：

```
网关启动
  → db.BootstrapSchema（CHIRON_SQL_BOOTSTRAP 默认开）
      ├─ 读 alembic_version 判断已到哪一版
      ├─ 库超前（有人用 Alembic 跑过新迁移）→ 一条都不执行
      ├─ 已最新 → 一条都不执行
      └─ 否则按文件名顺序执行待应用文件（simple protocol，多语句）
  → CheckSchemaVersion（期望版本 = .py 优先，缺则 head.txt）
  → 必需表校验
```

**为什么 SQL 文件必须用 simple protocol 执行**：一个文件里有 `BEGIN;` + 多条 DDL +
`COMMIT;`，扩展协议一次只允许一条语句。

## 6. 检查点

两套后端，由工作区是否含 `.git` 决定：

| 后端 | 存储 | 还原 |
|---|---|---|
| `plain` | CAS：`<state>/untracked/<sha[:2]>/<sha[2:]>` + `checkpoint_untracked` 清单 | 按清单写回，受保护路径跳过 |
| `git` | 临时 `GIT_INDEX_FILE` → `git add -A` → `write-tree` → `commit-tree` | `git cat-file blob <tree>:<path>` 写回 |

不变量（都有测试）：

- 清单不完整 → 409，不猜
- 受保护路径（`.env` 等）永不被写入或删除
- plain 后端拒绝执行 git 索引操作
- 还原前自动备份，且写入 `restore-intent` 意图文件；中断后可判断"上次还原没走完"

## 7. 事件与前端契约

SSE 事件类型以 `frontend-vue/src/composables/useChatSse.ts` 与 `sseProjection.ts` 为准：

`text` / `thinking` / `tool_call` / `tool_result` / `todo_updated` / `completion` /
`usage` / `turn_stats` / `steer` / `session_renamed` / `goal_continuation` /
`knowledge_retrieval` / `compaction` / `done` / `error`

**已知缺口**（如实记录，不是"待办"）：

- `compaction` 事件没有 `saved_tokens` 字段，前端会忽略这一项
- `LoopResult` 没有 token 记账，本地路径不发 `usage`（预算轴留空，不编造）

## 8. 追踪与监控

- 分布式追踪的 service 名已从 `"python-engine"` 改为 `"chiron-desktop"`
  （`internal/gateway/observability.go`）。既有看板/告警若按 `service.name`
  过滤，需要在升级说明里同步改名。
- 管理面 `/performance` 的 `python_engine` 字段是对外 JSON 契约；`mode` 区分
  `engine` / `go-only`。

## 9. 下一步

影子模式要能在隔离工作区里跑真实代码（Python / Node / JDK），但安装包不内置这些
运行时。设计见 [roadmap.md](roadmap.md)：按需下载、多版本并存、受控环境注入。

**动手前请先读它的 §2.2**——`tools.SandboxedEnv` 是白名单过滤且主动剥离
`PYTHONPATH` 等变量，"让运行时可用"必须走受控 overlay，不能放宽白名单。
