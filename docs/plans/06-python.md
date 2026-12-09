# P6 — Python 引擎收缩

前置：P4 通过。P5 与本阶段无依赖，可并行。

## 现状（`plans/inventory-python.md` 实测）

`python-engine/app/**/*.py` = **386 文件 / 102 680 行**，AST 解析 386/386 成功。
迁移单元 **31 个** = 30 个二级目录 + 1 个平台层（`app/` 根下 22 个单文件模块，含 1973 行的 `main.py`）。

两处结构性事实决定了本阶段的全部设计：

1. **存在一个强连通分量** `{agent, knowledge, memory, subagent, tools}` —— 互为顶层 import，
   彼此之间**不存在拓扑序**。「按目录一次一个」在这五个包上不成立。
2. **`observability` 零依赖、被 10 个包引用** —— 它是唯一的干净起点。

## 核心原则：实现序 ≠ 删除序

原计划把两者当同一件事，导致每步的完成定义自相矛盾：要求「Python 目录删除」的同时
要求「删后 sidecar 仍能启动」。8 个计划子系统里只有 `api` 入度为 0，其余 7 个删目录必炸。

本阶段拆成两条独立序列：

- **实现序 = 拓扑序**：从零依赖往上，每步只做「Go 侧落地 + 双跑对拍」
- **删除序 = 反向拓扑**：某个 Python 目录的**入边归零**之后，才单独删它

两条序列长度不同、节奏不同。中间态允许「Go 已实现、Python 仍在跑」，这是设计，不是欠债。

## 阶段

### A 前置（无 Go 产出，纯减面）

| 步 | 内容 |
|---|---|
| A1 | 删死代码：`contract`（595 行、0 入边）与 `prompts`（空文件）。**`llm` / `chaos` 不是死代码，已从本步移出** |
| A2 | 平台层 22 个根模块落地 Go：`config`（被 10 包 + 7 根模块引用）、`redis_keys`（11 包 25 条）、`paths`、`envmode`、`db`、`redis_client`、`event_bus`、`idle_shutdown`、`instance_liveness` 等 |
| A3 | 拆 `main.py` 的 5 个服务定位器：`get_gateway`（16 处）、`get_plugin_pool`（2）、`touch_user`、`get_redis`、`_session_cache` |

A1 实测修正（`inventory-python.md` 判错，已按证据改）：

`inventory-python.md:163` 把 `llm` 与 `chaos` 标成「仅 `main.py` 引用」，暗示那是可忽略的登记行。实际：

- **`llm` 是活的功能依赖**：`llm_client.embed` 作为 embedder 传给 `Consolidator`、`SummaryRecallStore`、
  `MemoryService`。删掉后 `_start_memory_service` 构造期抛异常并被 `main.py:421` 的 `except` 吞掉，
  L2 profile 与 L3 summaries 的向量化**静默失效**。删除门禁是「Go 侧有 embedding 对端」。
- **`chaos` 是请求路径代码**：`app.add_middleware(ChaosInjectionMiddleware)` 在 `create_app()` 里无条件执行。
  删它要改中间件栈（`main.py:2344/2346` + `config.py:210` 的 `chaos_enabled`），且它依赖的
  `ent_chaos_experiments` 表在 `migrations/` 里根本不存在——属于**功能下线决定**，不是减面。

因此 A1 的零风险删除量是 **595 行**，不是原计划写的 924 行。`llm` 与 `chaos` 的处置归入 A3。

A2 是重点：不先把 `config` 与 `redis_keys` 变成两边都能用的稳定契约，后面每一步都要重复翻译。

### B 底层（拓扑序，可顺序推进）

`observability` → `gateway` → `providers` → `middleware` → `trace` → `pricing` →
`skill` → `media` → `isolation` → `shellsafe` → `backends`

`gateway` 必须在 `providers` 之前：`providers → gateway` 是跨包最强顶层边（11 条，
`providers/{anthropic,openai,responses}.py`、`llm/gateway.py`）。先迁 providers 的话，
KeyRing / 限流 / 缓存 / 预算 / 熔断全留在 Python，Go 版只是个转发壳。

### C 拆解 SCC

`{agent, knowledge, memory, subagent, tools}` 五包互引，先拆接缝再谈迁移：

| 步 | 内容 |
|---|---|
| C1 | 拆三处接缝：`tools.registry` ↔ `agent.tool_policy`、`tools.context` ↔ `agent.runtime`、`main.get_gateway` |
| C2 | `memory`（+ interfaces） |
| C3 | `knowledge` |
| C4 | `subagent` |
| C5 | `tools` —— 按工具逐个，一次一个 |
| C6 | `agent` |
| C7 | `context` |

C1 是全阶段唯一的「必须先拆才能迁」动作。接缝没拆干净就动 SCC，会出现两边各写一套互相调用的代理层。

### D 其余

`queue` → `hooks` / `commands` / `shadow` → `mcp` / `plugins` → `api`

`api` 入度为 0，最后迁、最先删。

## 单个子系统的完成定义（两段）

**实现完成**（阶段 N 结束条件）：

1. Go 实现在 `internal/engine/<subsystem>/`
2. 契约与现有 HTTP 路由逐字段一致（同一份 JSON schema 断言）
3. 对拍：≥20 组真实请求，Python 与 Go 输出 JSON 深比较相等
4. 未迁部分照旧走 sidecar，sidecar 能正常启动

**删除完成**（等入边归零后单独执行）：

5. `python-engine/app/<subsystem>/` 目录消失
6. `main.py` 注册表同步删除，且 sidecar 仍能启动
7. 不存在「两边都活着等以后切」

第 4 条与第 6 条的差别就是原计划的致命错误：前者在实现阶段验收，后者在删除阶段验收。

## 边界

- 一次只推进一步，上一步「实现完成」才开下一步
- `internal/api` 的路由层不动，只换下游：`internal/engine/python_client.go` → 本地实现
- 迁移期间 `python-engine` 始终是可运行整体
- 死亡代码在 A1 一次清掉，不留到后面

## 高风险项

`inventory-python.md` 第 4 节列了 **14 项**：有状态的、有并发语义的、依赖 GIL 假设的、
依赖 Python 动态特性的。每项在开工前单独确认处置方式，不靠「迁的时候再说」。

已知的三类：

- `core/context_bus.py` 走 Redis pub/sub，`task_router.py`（900 行）5 处惰性 import 跨包
- SCC 五包的循环引用——Go 侧必须用接口倒置打断，不能照搬
- 依赖 Python 生态特有库的子系统（providers 的 SDK、knowledge 的解析栈）

## 收尾条件

`python-engine/` 与 `desktop-local/` 全部消失，`go.mod` 无 Python 进程管理代码，
冷启动不拉起任何解释器。

**并且**：P4-2 为「引擎回调网关」保留的那个回环 `http.Server` 可以撤掉——
引擎在进程内之后，内部回调改走直接函数调用，不再需要 `GATEWAY_INTERNAL_URL`。
这是 P4-2 遗留的最后一条网络暴露面，只有这一步能关掉它。
