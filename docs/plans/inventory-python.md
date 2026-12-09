# Python 子系统依赖清单（P6 前置审计）

> 目的：用实际 import 关系验证 `docs/plans/06-python.md` 的迁移顺序是否可行。
> 本文只读审计，未修改任何源码。所有结论附文件路径或 import 语句计数。

## 0. 口径与方法（可复核）

- 解析对象：`python-engine/app/**/*.py`，共 **386** 个文件、**102,680** 行；AST 解析成功 386/386（0 个语法失败）。
- 迁移单元：`app/` 下 **30 个二级目录** + **1 个平台层**（`app/` 根下 22 个单文件模块，含 `main.py`），共 **31 个迁移单元**。
- 边分两类，语义完全不同，必须分开看：
  - **顶层（import 期）**：模块加载即执行。删掉目标目录会让剩余 Python 进程**启动即崩**。
  - **惰性 `L`（函数内 / `TYPE_CHECKING`）**：只有走到该代码路径才执行。删掉目标目录会让剩余进程**运行到该分支才 500**。
- 计数单位是 **import 语句条数**，不是文件数。表格里 `gateway 11+2L` = 11 条顶层 import + 2 条惰性 import。
- 文件数口径校正：`app/` = 386；`python-engine/` 全树 = 404（多出 `acp_adapter` 5、`evals` 11、`mcp_broker.py`、`plugin_runner.py`）；另有 `desktop-local` 21、`pageindex-service` 8、`sandbox-service` 1。"约 499 个 py" 在本仓库无法复现（连 `scripts` 32 个算进去也只有 466），本文一律以 **app/ 386** 为分母。
- 计划覆盖度：`06-python.md` 列的 8 个子系统共 `7+15+56+17+15+67+30+24 = 231` 个文件 = **59.8%**；未列入的 **155** 个文件（133 个目录文件 + 22 个平台层文件）= **40.2%** 没有任何迁移步骤。

---

## 1. 子系统表

`ROOT` = `app/` 根下 22 个模块（`main.py` 1973 行、`config.py`、`db.py`、`db_client.py`、`redis_client.py`、`redis_keys.py`、`http_client.py`、`paths.py`、`audit_log.py`、`isolation_policy.py`、`kb_access.py`、`session_store.py`、`run_registry.py`、`run_gate.py`、`envmode.py`、`event_bus.py`、`idle_shutdown.py`、`instance_liveness.py`、`engine_registry.py`、`crash_forensics.py`、`deps.py`、`__init__.py`）。

| 子目录 | .py | 行数 | 对外暴露的路由前缀 / 入口 | import 了哪些兄弟子系统（顶层+惰性） | 被哪些兄弟 import（顶层+惰性） |
|---|---|---|---|---|---|
| `ROOT` 平台层 | 22 | 5,675 | `/healthz` `/readyz` `/info` `/metrics` `/healthz/providers` `POST /v1/gateway/sync-routes` `POST /v1/gateway/reset-breaker`（main.py 7 条）；装配约 30 个 `_start_*` | 全部 30 个包，均为惰性（agent 15L、memory 14L、tools 11L、middleware 1+10L…） | `config` 10 包顶层(29 条)+7 个根模块、`redis_keys` 11 包(25 条)+2 个根模块、`isolation_policy` 3 包(8)、`db` 2 包(7)、`http_client` 3 包(4)、`audit_log` 4 包(4)、`redis_client` 3 包(3)、`kb_access` 2 包(2)、`main` 惰性 21 处 |
| `core` | 7 | 2,827 | 无路由；入口 `core.capabilities.get_registry()`（被 `api/capabilities.py` 用）、`core.context_bus`（Redis pub/sub）、`core/task_router`(900 行) | tools 0+5L, gateway 0+2L, providers 0+1L, trace 0+1L | api 3+1L |
| `providers` | 15 | 2,089 | 无路由；入口 `providers.named` / `catalog`；契约 `gateway.provider.ChatMessage` | **gateway 11+2L**, observability 0+2L | api 2+6L, agent 0+4L, gateway 0+4L, knowledge 0+2L, memory 0+2L, context/core/media/skill 各 0+1L |
| `tools` | 56 | 14,601 | `GET /v1/tools`（api/tools.py 1 条）；真正执行面在 `agent.tool_execution` + Go `tool_handler.go`/`tool_broker.go` | subagent 7+7L, agent 2+21L, skill 2+1L, gateway 2, media 1+4L, shellsafe 1+3L, knowledge 1+1L, memory 1+1L, observability 1, isolation 0+16L, backends 0+12L, shadow 0+7L, middleware/trace/plugins 0+1L | **agent 12+50L**, api 6+14L, plugins 2+3L, backends 2+2L, hooks 2+2L, mcp 2+2L, knowledge 2+1L, subagent 1+14L, shadow 1+5L, commands 1+1L, memory 1, gateway 0+8L, core 0+5L, skill 0+5L, isolation/queue 0+3L, middleware/trace 0+2L, media/pricing 0+1L |
| `memory` | 17 | 5,814 | `/v1/memory/*` 16 条（status/profile/purge/search/organize/summaries/conflicts） | interfaces 2, tools 1, gateway 1, providers 0+2L, middleware 0+1L | api 2, agent 1+3L, tools 1+1L, context 0+2L, queue 0+2L, commands 0+1L |
| `knowledge` | 15 | 1,967 | `/v1/kb/*` 19 条 + `/v1/knowledge`（`public_router`） | tools 2+1L, providers 0+2L | api 6+7L, tools 1+1L, agent 0+3L, mcp 0+2L, gateway 0+1L |
| `agent` | 67 | 23,950 | `/v1/agents/dispatch`、`/v1/agent/approval`、`/v1/agent/interactions*`、`/v1/chat/submit`、`/v1/chat/sessions/*/messages`、`/v1/chat/completions`、`/v1/agent/output-controls` | tools 12+50L, gateway 5+3L, subagent 3+22L, trace 1+3L, memory 1+3L, skill 1, observability 0+6L, context 0+6L, media 0+5L, providers 0+4L, middleware 0+4L, knowledge/hooks/shadow 各 0+3L, commands/backends 0+1L | api 9+17L, queue 3+7L, tools 2+21L, subagent 2+8L, shadow 0+3L, commands 0+2L, media 0+1L |
| `api` | 30 | 9,636 | `api_router` 合并 28 个 router / 123 条路由（`api/__init__.py`） | agent 9+17L, tools 6+14L, knowledge 6+7L, core 3+1L, providers 2+6L, shadow 2+2L, memory 2, subagent 1+7L, skill 1+3L, queue 1+1L, context/mcp 各 1, plugins 0+6L, observability/media/isolation 各 0+2L, pricing 0+1L | **无（入度 0）** |
| `subagent` | 24 | 4,988 | `/v1/internal/subagent/run`、`/dispatch`、`/runs/*/rerun`、`/runs/*/steer`（4 条） | observability 3, agent 2+8L, tools 1+14L, mcp 0+2L, isolation/queue/gateway 各 0+1L | tools 7+7L, agent 3+22L, api 1+7L, hooks 0+3L, queue 0+2L, gateway 0+1L |
| `gateway` | 17 | 3,686 | 自身无 HTTP 面；`main.py` 暴露 2 条 gateway 控制路由；被 providers/agent 直接调用 | observability 1+2L, tools 0+8L, providers 0+4L, subagent/knowledge 各 0+1L | **providers 11+2L**, agent 5+3L, tools 2, memory 1, middleware 1, core 0+2L, subagent 0+1L |
| `queue` | 11 | 3,618 | `/internal/jobs` 3 条（api/jobs.py） | observability 4+2L, agent 3+7L, tools 0+3L, subagent/memory 各 0+2L | api 1+1L, subagent 0+1L |
| `isolation` | 11 | 4,958 | 无路由；`python -m app.isolation`（`__main__.py`）+ Go `isolation_settings.go` 转发 | tools 0+3L | tools 0+16L, api 0+2L, hooks 0+2L, mcp/skill/subagent 各 0+1L |
| `shadow` | 11 | 3,903 | `/v1/internal/shadow/*` 13 条 | tools 1+5L, agent 0+3L | api 2+2L, tools 0+7L, agent 0+3L, backends 0+2L |
| `plugins` | 11 | 2,330 | `/v1/plugins/status`、`/reload`、`/builtin`、`/zcode`、`/v1/commands`（5 条） | tools 2+3L, backends 2, mcp 1+3L, observability 1 | api 0+6L, mcp 0+3L, skill 0+2L, tools 0+1L |
| `mcp` | 6 | 2,071 | `/v1/internal/mcp-oauth/*` 4 条（`api/internal_mcp_oauth.py`） | tools 2+2L, plugins 0+3L, knowledge 0+2L, isolation 0+1L | plugins 1+3L, api 1, subagent 0+2L |
| `skill` | 6 | 2,020 | `/v1/skills*` 10 条 | trace 1, tools 0+5L, plugins 0+2L, providers/isolation 0+1L | tools 2+1L, api 1+3L, agent 1, backends 0+1L |
| `media` | 8 | 1,078 | 无 Python 路由（媒体面在 Go `internal/api/media_*.go`）；供 agent 附件/图片/PDF | providers/tools/agent 各 0+1L | tools 1+4L, agent 0+5L, api 0+2L |
| `observability` | 7 | 562 | `/metrics`（main.py）+ OTLP exporter | 无 | middleware 5, queue 4+2L, subagent 3, gateway 1+2L, plugins 1, pricing 1, tools 1, agent 0+6L, api/providers 0+2L |
| `middleware` | 7 | 382 | 全局 ASGI：auth / metrics / privacy / rate_limit / request_context / error_handler | observability 5, gateway 1, tools 0+2L | trace 1, agent 0+4L, memory/tools 0+1L |
| `backends` | 8 | 1,340 | 无路由；`backends.__init__` 选 local / filestore / remote_exec | tools 2+2L, shadow 0+2L, skill 0+1L | plugins 2, tools 0+12L, agent 0+1L |
| `hooks` | 7 | 1,524 | 无路由；`hooks.manager` 事件钩子 | tools 2+2L, subagent 0+3L, isolation 0+2L | agent 0+3L |
| `context` | 4 | 681 | `/v1/context/condense` | memory 0+2L, providers 0+1L | api 1, agent 0+6L |
| `commands` | 3 | 315 | `/v1/commands`（经 `api/plugins.py`） | tools 1+1L, agent 0+2L, memory 0+1L | agent 0+1L |
| `pricing` | 2 | 463 | `/v1/system/price-sync` | observability 1, tools 0+1L | api 0+1L |
| `trace` | 2 | 184 | 无路由；`trace.record_span` | middleware 1, tools 0+2L | agent 1+3L, skill 1, core/tools 0+1L |
| `shellsafe` | 2 | 950 | 无路由；`shellsafe.inline_code`（779 行） | 无 | tools 1+3L |
| `interfaces` | 4 | 144 | 无（`LLMProvider`/`CacheClient`/`VectorStore` Protocol） | 无 | memory 2 |
| `contract` | 1 | 595 | 无 | 无 | **无（入度 0，死代码）** |
| `chaos` | 3 | 265 | 无；`ChaosInjectionMiddleware` 仅 `main.py:2344` 引用 | 无 | 无（仅 main） |
| `llm` | 1 | 64 | 无；`llm_client` 仅 `main.py:349,372` 引用 | 无 | 无（仅 main） |
| `prompts` | 1 | 0 | 空目录占位 | 无 | 无 |

**结构性读数（这张表里最要紧的四件事）**

1. `tools` 是全网枢纽：**20 个包引用它、156 条 import**；`api` 是唯一入度为 0 的包。
2. `observability` 是唯一零依赖且被 10 个包引用的包 —— 真正的迁移起点。
3. 30 个目录里存在**一个 import 期强连通分量**：`{agent, knowledge, memory, subagent, tools}`。这 5 个包互为顶层 import，任何拓扑排序都不存在。
4. `providers → gateway` 是跨包最强的一条**顶层**边（11 条语句：`providers/anthropic.py:10-12`、`providers/openai.py:9-11`、`providers/responses.py:10-12`、`providers/llm/gateway.py:7-8`），而 `gateway` 在 `06-python.md` 里根本没出现。

---

## 2. 顺序校正

### 2.1 实际依赖图（import 期，去掉平台层）

```
                 ┌──────────────────────────── 独立（闭包=0）────────────────────────────┐
                 │ core(0)  media(0)  isolation(0)  shellsafe(0)  interfaces(0)           │
                 │ context(0)  chaos(0)  llm(0)  prompts(0)  contract(0)                  │
                 └───────────────────────────────────────────────────────────────────────┘

  observability  ← 零依赖，10 包引用
      ├── gateway            (→ observability 1)          ← providers 依赖它 11 条顶层
      ├── pricing            (→ observability 1)
      ├── middleware         (→ gateway 1, observability 5)
      ├── providers          (→ gateway 11)
      ├── trace              (→ middleware 1)
      └── skill              (→ trace 1)

  ╔════════════════ 强连通分量 SCC-5：互为顶层 import，不可拓扑排序 ════════════════╗
  ║  tools    → agent 2, subagent 7, skill 2, gateway 2, knowledge 1, memory 1,      ║
  ║             media 1, shellsafe 1, observability 1                                ║
  ║  agent    → tools 12, gateway 5, subagent 3, memory 1, skill 1, trace 1          ║
  ║  subagent → agent 2, tools 1, observability 3                                    ║
  ║  memory   → gateway 1, interfaces 2, tools 1                                     ║
  ║  knowledge→ tools 2                                                              ║
  ╚═════════════════════════════════════════════════════════════════════════════════╝

  依赖 SCC 的上游（只能等 SCC 拆完）：
    shadow → tools 1        backends → tools 2      hooks → tools 2
    mcp → tools 2           commands → tools 1      plugins → backends 2, mcp 1, tools 2
    queue → agent 3         api → 19 个包（入度 0，是唯一的"叶子"）
```

拓扑分层（import 期，`L0` 表示不 import 任何兄弟包）：

| 层 | 包 |
|---|---|
| L0 | chaos, context, core, interfaces, isolation, llm, media, observability, shellsafe |
| L1 | gateway, pricing |
| L2 | middleware, providers |
| L3 | trace |
| L4 | skill |
| **SCC** | **agent, knowledge, memory, subagent, tools**（互为依赖，无拓扑序） |
| SCC 之上 | shadow, backends, commands, hooks, mcp, plugins, queue, api（只依赖 SCC、不被 SCC 在 import 期反向依赖） |

### 2.2 原顺序的具体错误

`06-python.md` 的顺序：core → providers → tools → memory → knowledge → agent → api → subagent。

**E1（致命，否定全表）完成定义第 4 条与依赖图自相矛盾。**
第 4 条要求「Python 侧该目录删除」，验收第 3 条要求「Python 侧删除后 sidecar 仍能启动」。但 8 个计划子系统里只有 `api` 入度为 0：

| 计划步骤 | 包 | 仍留在 Python 的入边 | 删目录后谁会在 import 期崩 |
|---|---|---|---|
| 1 | `core` | api 3+1L | `api/*.py` 启动即 ImportError |
| 2 | `providers` | api 2+6L, gateway 0+4L, knowledge 0+2L, memory 0+2L, agent 0+4L, context/core/media/skill 各 0+1L（9 个包） | gateway/agent/knowledge 的运行期调用链 |
| 3 | `tools` | 20 个包 / 156 条 | agent 顶层 12 条、api 顶层 6 条等，sidecar 直接起不来 |
| 4 | `memory` | api 2, agent 1+3L, tools 1+1L, context/queue/commands | agent、tools、api |
| 5 | `knowledge` | api 6+7L, tools 1+1L, agent/mcp/gateway | api（6 条顶层） |
| 6 | `agent` | api 9+17L, queue 3+7L, tools 2+21L, subagent 2+8L, shadow/commands/media | api、queue、tools |
| 7 | `api` | 无（入度 0） | 无人 —— 这一步反而是唯一合法的删目录点 |
| 8 | `subagent` | tools 7+7L, agent 3+22L, api 1+7L, hooks/queue/gateway | tools、agent（6 个包 / 53 条） |

结论：**计划 8 步里 7 步违反它自己的完成定义**。要么允许「保留空壳转发」，要么必须改顺序 —— 二者必选一，现在的写法执行不下去。

**E2（第 1 步）core 的入选理由不成立。**
`core` 的行数 2,827、`core/context_bus.py` 用 `asyncio` + Redis pub/sub（`from app.redis_client import aclose_pubsub`、`from app.redis_keys import rkey`），`core/task_router.py`（900 行）在 5 处惰性 import 到 `app.tools.context`、`app.tools.registry`（`capabilities.py:298-299,496-497`）、`app.gateway.provider`、`app.main.get_gateway`（`capabilities.py:309-310`、`task_router.py:256,276`）、`app.providers.session_context`（`task_router.py:133`）、`app.trace`（`task_router.py:747`）。它不是「无状态工具」，而是**带 Redis 状态 + 依赖 4 个兄弟包的注册表/路由逻辑**。import 期闭包确实是 0（这是它唯一的优点），但「最快验证通路」的期望会落空：Go 侧 core 一上线就要回连 Python 的 tools/gateway/providers。

**E3（第 2 步）providers 被 gateway 顶层依赖 11 条，而 gateway 不在计划里。**
证据：`providers/anthropic.py:10-12`、`openai.py:9-11`、`responses.py:10-12`、`llm/gateway.py:7-8` 全部是顶层 `from app.gateway...`。`providers` 迁到 Go 时，KeyRing 轮转（`gateway/key_ring.py` 343 行）、限流（`ratelimit.py`）、缓存（`cache.py` 429 行）、预算（`budget.py`+`budget_reserve.py`）、熔断（`circuit_breaker.py`）都还在 Python 侧 —— Go 版 providers 只能变成「Python gateway 的转发壳」，收益为负，且这正是任务描述里说的「迁到一半发现被依赖方还在 Python 侧」。**providers 与 gateway 必须同一批，且 gateway 先行。**

**E4（第 3 步）tools 不能按目录整包迁，它是 SCC 成员 + 枢纽。**
`tools` 入边 20 个包/156 条，且与 `agent`（顶层互引 2↔12）、`subagent`（1↔7）互为顶层依赖。它还有 16 条惰性 import 指向 `isolation`、12 条指向 `backends`、7 条指向 `shadow` —— 这三个包**都不在计划里**，迁 tools 会一路拖出 3 个未计划的子系统。「一次一个工具」的思路是对的，但单位必须是「工具实现」，注册表/上下文/策略三处接缝必须先拆（见 2.3 的 C1）。

**E5（第 4/5 步）两条理由与代码相反。**
计划写「memory 依赖 core 落地」「knowledge 依赖 memory」。实测：`memory → core` = **0 条**；`knowledge → memory` = **0 条**（两处 grep 均为 0）。真实边是 `memory → interfaces 2, tools 1, gateway 1, providers 0+2L, middleware 0+1L`、`knowledge → tools 2+1L, providers 0+2L`。**memory/knowledge 都排不到 core 之后，真正卡住它们的是 tools**（`memory→tools 1` 顶层、`knowledge→tools 2` 顶层、`tools→knowledge 1` 顶层）。

**E6（第 6 步）agent 放这里最危险：它下游有 8 个未计划包。**
`agent` 顶层 import 了 `tools 12, gateway 5, subagent 3, trace 1, memory 1, skill 1`，惰性依赖再加 `observability 6, context 6, media 5, providers 4, middleware 4, knowledge/hooks/shadow 各 3, commands/backends 各 1` —— 其中 8 个包在计划里没有任何步骤。若前 5 步真按计划删了目录，agent 的顶层 import 会有一半指向「已被删除」或「已换成 Go 但没有 Python 接口」的模块，此时 sidecar 既起不来也退不回去。

**E7（第 7/8 步）subagent 与 api 的顺序颠倒。**
`subagent` 入边 6 包/53 条（tools 7+7L、agent 3+22L、api 1+7L、hooks 0+3L、queue 0+2L、gateway 0+1L），`api` 入边 0。subagent 必须在 tools/agent 之前迁完；计划把它排最后 = 在 hub 已经动过之后才动它的上游，是最容易连续返工的位置。

**E8（整表缺失）平台层与装配层完全没进计划。**
`app/` 根 22 个模块 5,675 行，被所有包在 import 期引用：`config` 10 个包（29 条）+7 个根模块、`redis_keys` 11 个包（25 条）+2 个根模块、`isolation_policy` 3 个包（8 条）、`db` 2 个包（7 条）、`http_client` 3 个包（4 条）、`audit_log` 4 个包（4 条）、`redis_client` 3 个包（3 条）。`main.py` 1973 行/58 个函数/约 30 个 `_start_*` 引导，并对外提供 `get_gateway`（**16 处**引用：api 11、core 2、queue 1、skill 1、tools 1）、`get_plugin_pool`（2）、`touch_user`、`get_redis`、`_session_cache` 五个服务定位器。不先处理这层，任何一步迁完都会留下「Go → Python」的反向调用，且删不掉它。

**E9（漏项）计划漏了 22 个目录共 133 个文件。**
`gateway` 17、`queue` 11、`isolation` 11、`shadow` 11、`plugins` 11、`backends` 8、`media` 8、`hooks` 7、`observability` 7、`middleware` 7、`mcp` 6、`skill` 6、`context` 4、`interfaces` 4、`chaos` 3、`commands` 3、`pricing` 2、`trace` 2、`shellsafe` 2、`contract` 1、`llm` 1、`prompts` 1。其中 `gateway`/`observability`/`isolation`/`middleware` 是别人的**上游**，漏掉它们不只是「少做一步」，而是让已列步骤无法成立。

### 2.3 建议的最终顺序

原则两条：① **实现顺序 = 拓扑顺序**（Go 实体的依赖先就位）；② **删除顺序 = 反向拓扑**（被引用方要等所有引用方迁完才可删）。`06-python.md` 把两者当成同一件事，这是 E1 的根因。建议把完成定义第 4 条改为「Go 实现上线 + Python 侧改为薄转发」，最后统一删空壳。

**阶段 A — 前置（不迁业务，但不做则后面全废）**

| # | 内容 | 证据 / 理由 |
|---|---|---|
| A1 | 删死代码：`contract`(595 行，0 入边)、`prompts`(0 行)、`llm`(64 行，仅 `main.py:349,372`)、`chaos`(265 行，仅 `main.py:2344`) | 省 924 行、4 个单元，零风险 |
| A2 | 平台层 22 个根模块 → Go（`main` 装配除外，见 A3；其余为 `config`/`redis_keys`/`redis_client`/`db`/`db_client`/`http_client`/`paths`/`audit_log`/`kb_access`/`isolation_policy`/`session_store`/`run_registry`/`run_gate`/`envmode`/`event_bus`/`idle_shutdown`/`instance_liveness`/`engine_registry`/`crash_forensics`/`deps`/`__init__`） | `config` 被 10 个包顶层引用（29 条）、`redis_keys` 被 11 个包（25 条）；Go 侧已有 `internal/settings`、`internal/db`、`internal/engine` |
| A3 | 拆 `main.py` 的 5 个服务定位器（`get_gateway` 16 处、`get_plugin_pool` 2、`touch_user`、`get_redis`、`_session_cache`）与约 30 个 `_start_*` 引导 | 21 处惰性引用跨 5 个包，是「Go→Python 反向调用」的唯一来源 |

**阶段 B — 底层（import 期闭包 0–4，可真正独立上线）**

| # | 单元 | 依赖前提 | 备注 |
|---|---|---|---|
| B1 | `observability` | 无（闭包 0） | 被 10 个包引用；先落地 OTLP/Prometheus/slog |
| B2 | `gateway` | observability | 补 06 的漏项；含 main.py 的 2 条 `/v1/gateway/*` 路由 |
| B3 | `providers` | gateway | 顶层 11 条 → gateway，必须紧随其后 |
| B4 | `middleware` | gateway, observability | 全局 ASGI，Go 侧 `internal/api/middleware.go` 已有骨架 |
| B5 | `trace` | middleware | 2 个文件 184 行，纯 span 写入 |
| B6 | `pricing` | observability | 2 个文件 463 行 |
| B7 | `skill` | trace | 顶层→trace 1；惰性→tools/plugins/providers |
| B8 | `media` | providers(惰性) | import 期闭包 0，实现可前置，删除等 agent/tools/api |
| B9 | `isolation` | 无（闭包 0） | 11 文件 4,958 行，ctypes 258 处 → Go 收益最大 |
| B10 | `shellsafe` | 无 | 只被 tools 引用 4 条，779 行纯解析 |
| B11 | `backends` | 与 C1 的 tools 接缝对齐 | 26 处 `to_thread` → goroutine，成本低 |

**阶段 C — 拆 SCC-5（必须成组推进，不能按目录一次一个）**

| # | 内容 | 理由 |
|---|---|---|
| C1 | 先拆三处接缝：`tools.registry` ↔ `agent.tool_policy`/`tool_execution`；`tools.context` ↔ `agent.runtime`；`main.get_gateway` ↔ `core`/`providers` | 这三处是 SCC 里唯一「窄」的耦合面（`getattr` 动态派发在 agent 120+ 处、tools 51 处），接缝不拆就是在循环里打转 |
| C2 | `memory`（17 文件 5,814 行）→ `interfaces` 一并处理 | 依赖 gateway 1 顶层；与 queue/context/commands 是惰性边 |
| C3 | `knowledge`（15 文件 1,967 行） | `→tools 2` 顶层，必须在 C1 之后 |
| C4 | `subagent`（24 文件 4,988 行） | 被 tools 7/agent 3 顶层引用，**必须早于 C5/C6** |
| C5 | `tools`（56 文件 14,601 行）按工具逐个迁，注册表保持转发 | 「一次一个工具」在工具级成立，在目录级不成立 |
| C6 | `agent`（67 文件 23,950 行，`runtime.py` 4,208 行） | 16 个包的下游，最后动主体 |
| C7 | `context`（4 文件 681 行） | 惰性依赖 memory 2，接口在 C2 定 |

**阶段 D — 其余与表面**

| # | 单元 | 依赖前提 |
|---|---|---|
| D1 | `queue`（11 文件 3,618 行） | `→agent 3` 顶层，必须等 agent |
| D2 | `hooks`、`commands`、`shadow` | `→tools` 顶层 |
| D3 | `mcp`、`plugins` | `→tools/backends/mcp`，plugins 还动态加载 Python 模块（见第 3 节 plugins 行） |
| D4 | `api`（30 文件 9,636 行 / 123 条路由） | 入度 0、依赖闭包 19 个包，天然最后 |

**删除门禁（每单元「可删目录」的判据）**：该包的所有入边（顶层 + 惰性）已在 Go 侧有对端。按此判据，`api`/`contract`/`chaos`/`llm`/`prompts` 是唯五可以立即删的单元，其余 26 个都必须经过薄转发期。

---

## 3. 每个子系统的 Go 迁移成本要点

| 单元 | Python 生态特有依赖（证据） | Go 侧替代 | 成本备注 |
|---|---|---|---|
| `observability` | `opentelemetry` 7 处/4 文件（`genai.py`、`tool_spans.py`、`tracing.py`）、`prometheus_client`、`structlog` 14 处（`logging.py`）、`psutil` 3 处、grpc exporter | otel-go + otlp-grpc、client_golang、`log/slog`、gopsutil | `structlog` 的 contextvars 绑定语义要在 slog 里手工重做 |
| `gateway` | `aiohttp` 顶层 1（`router.py`，SSE 流）、`redis` 4、`asyncio.Lock` 4 处 | net/http + Flush、go-redis v9 | 限流/租户配额 Go 侧已有 `distributed_ratelimit.go`、`tenant_rate_limiter.go` 可复用 |
| `providers` | `anthropic==2.8.0`（`providers/anthropic.py` 418 行）、`openai==3.60.0`（`openai.py` 303 行、`responses.py` 308 行）、`pymilvus` 2、redis 1 | anthropic-sdk-go、openai-go、milvus-sdk-go | 两套 SDK 的 message/stream/工具调用结构不同；`reasoning_contract.py`(91)、`effort.py`、`sdk_compat.py`(27) 是自研契约，需手写映射；`responses.py` 在 Python 侧已自研 HTTP（见 `requirements.txt` 注释），Go 反而更直接 |
| `middleware` | `starlette` 17 处、`PyJWT`（`middleware/auth.py`） | 已有 `internal/api/middleware.go` + golang-jwt | 低 |
| `trace` / `pricing` / `shellsafe` / `context` | 无重依赖（pricing 用 httpx） | 直接实现 | 低；`shellsafe/inline_code.py` 779 行是纯解析，可逐条对拍 |
| `skill` | `httpx` 3（`skill/manager.py:682` 里 `importlib.util.find_spec("httpx")` 探测）、`importlib` 探测 | net/http | 低 |
| `media` | `boto3`/`botocore`（`media/s3_store.py`）、`Pillow`（`media/analyzer.py` EXIF）、`pypdf`（`pdf_text.py`）、`python-docx`（`attachments.py`、`analyzer.py`）、`openpyxl` | aws-sdk-go-v2、`image/*`、pdf 解析库、excelize、docx 库 | 5 个格式库各有一个 Go 对端，但**输出字节级一致性**要单独对拍 |
| `isolation` | `ctypes` 258 处（`win.py` 55、`win_launch.py` 117、`win_token.py` 86、`elevated_client.py` 11、`elevated_helper.py` 4）、`subprocess`、`threading.Thread` 6、`asyncio` 原语 3 | `golang.org/x/sys/windows`（token/ACL/job object），无需 ctypes | 4,958 行里 `win_launch.py` 1,130 + `win_token.py` 621 是主要工作量；Go 侧可去掉整个「特权 helper 子进程 + 本地 HTTP server」结构 |
| `backends` | `httpx`、26 处 `asyncio.to_thread`（阻塞 IO 卸载）、`Protocol` 运行期 `isinstance` 检查（`composite.py:67,105`） | goroutine + 显式接口 | 结构成本低；`runtime_checkable Protocol` 的鸭子判定要换成显式能力接口 |
| `memory` | `pymilvus` 5 处/4 文件（`manager.py`、`summaries.py`、`summary_store.py`、`vector_backend.py`）、`redis` 4、`app.db` 2、`config` 9 | milvus-sdk-go（默认后端是 pg，可用 pgvector）、go-redis、pgx | `service.py` 1,461 行是主体；双后端（pg/milvus）语义要逐一确认 |
| `knowledge` | `boto3`/`botocore`（`knowledge/blob.py`）、`cryptography`（`knowledge/crypto.py`）、`python-docx`（`remote.py`）、`pypdf` | aws-sdk-go-v2、`crypto/aes-gcm`、docx/pdf 库 | **`crypto.py` 的算法与 Go `internal/settings` 同构**（`requirements.txt:27` 注释明说）→ 已有 Go 对端，直接复用，注意密钥格式逐字节一致 |
| `agent` | `ctypes` 17 处（`git_checkpoint.py:1632-1642` 用 `advapi32`/`kernel32` 操作安全描述符）、`Pillow`、`jsonschema`（`subagent_runner.py`）、`redis_client` 22、`db` 15 | go-git 或 exec git、x/sys/windows、jsonschema-go | 23,950 行；`git_checkpoint.py` 1,939 + `checkpoint_service.py` 723 + `compaction.py` 990 + `runtime.py` 4,208 是四个大块 |
| `tools` | `playwright` 16 处（`browser.py`）、`uiautomation` 4 处（`computer.py`）、`bs4`（`web.py`）、`jsonschema`（`arg_validation.py`）、`openpyxl`、`Pillow`、`aiohttp`、`httpx` 5 | chromedp/go-rod、Win32 UIA（COM，无现成 Go 封装）、goquery、jsonschema-go、excelize | `computer.py` 是最硬的一块：Python 侧靠 `uiautomation` 包，Go 需要手写 COM 调用 |
| `subagent` | `redis_client` 11、`db` 4、`httpx` 1 | 直接实现 | 24 文件 4,988 行，无专属 SDK，成本在状态机对拍 |
| `queue` | `redis` 5（含 **6 处 `redis.eval` Lua 脚本**：`queue/idempotency.py:207,236,250,273,295,329`）、`db` 5、`config` 7 | go-redis `Script`/`NewScript`、pgx | Lua 脚本必须逐字节搬过去，否则幂等键语义漂移 |
| `shadow` | `git worktree` 操作（`worktree.py` 699、`manager.py` 1,451）、6 处 `to_thread` | exec git 或 go-git | 与 `agent/git_checkpoint.py` 共用 git 仓库状态，两者要同批设计 |
| `mcp` | `httpx` 4、`redis` 1、3 处 `asyncio.Lock` + 3 处 `asyncio.shield` | mcp-go 或自实现 JSON-RPC(stdio/SSE) | `client.py` 859 + `oauth.py` 446 + `oauth_flow.py` 303 |
| `plugins` | `importlib.util.spec_from_file_location`（`plugins/extensions.py:100-103`）**动态加载任意 Python 文件**；`aiohttp` 1；`owner_lease` 235 | **无等价物** | 这是最不能机械迁移的一处：插件宿主语义要重新设计（子进程 / wasm / 仅数据描述符），须单独立项 |
| `api` | `fastapi` 33、`pydantic` 17、`httpx` 4、9 处 `to_thread`、`api/audio.py` 懒加载 `faster_whisper`、`api/deps.py` 用 `importlib.metadata`、`internal_diagnostics.py` 读 `alembic` | 已有 `internal/api`（206 个 Go 文件）+ 手写 struct 校验 | pydantic 的字段别名、默认值、校验错误结构是契约的一部分；`faster-whisper`（ctranslate2/onnxruntime，`requirements.txt:68-78` 注明 100–200MB）**Go 侧无对端，只能保留独立进程或改云 API** |
| `ROOT` 平台层 | `fastapi`/`uvicorn`、`pydantic_settings`、`asyncpg` 7、`redis.asyncio`、`prometheus_client`、`opentelemetry`、`httpx` | net/http、internal/settings、pgx、go-redis、client_golang、otel-go | `crash_forensics.py` 15,353 字节：崩溃取证依赖 Python 异常/traceback 结构，Go 的 panic/recover 模型不同 |
| `llm` / `chaos` / `contract` / `prompts` | `llm/client.py:1` `sentence_transformers` | 不迁（删除） | 仅 `main.py` 引用或 0 入边 |
| `interfaces` | 纯 `Protocol`（`llm.py`/`cache.py`/`vectorstore.py`） | Go interface | 随 memory/providers 一起处理 |

---

## 4. 高风险项（14 项）

| # | 单元 | 风险类型 | 证据 | 为什么危险 |
|---|---|---|---|---|
| 1 | `ROOT: main.py` | 有状态装配 | 1,973 行 / 58 函数 / 约 30 个 `_start_*`；5 个服务定位器被 21 处惰性引用（`get_gateway` 16 处） | 装配逻辑与生命周期耦合，任何子系统切换都要改动这里；先拆才能迁，但它自己不在任何迁移步骤里 |
| 2 | `agent/runtime.py` | 并发语义 + 事件循环假设 | 4,208 行；`asyncio.create_task` 11、`Semaphore` 2、`RLock` 1、`Queue` 1、`asyncio.get_running_loop` 7、`loop.time` 6、`yield` 61 | 大量「单事件循环内有效」的假设；Go 里对应的是真并发，取消/中断/超时语义必须逐一对拍 |
| 3 | `agent/git_checkpoint.py` | Win32 特权 + 有状态文件系统 | 1,939 行；`git_checkpoint.py:1632-1642` `ctypes.WinDLL("advapi32"/"kernel32")` 操作安全描述符；同目录 `checkpoint_service.py` 723、`checkpoint_maintenance.py` 611 | 混了 git plumbing + Windows ACL + 并发写；`internal/api/checkpoint_*.go` 已有 Go 侧，需确认谁是权威 |
| 4 | `isolation/win*.py` | 特权 / 线程 / 进程 | 4,958 行；`ctypes` 258 处；`threading.Thread` 6（`elevated_helper.py:166,363` 用 daemon 线程跑本地 HTTP server）；`subprocess`；17 个模块级 `global` | 依赖「提权 helper 子进程」这一结构；Go 版若只做 API 平移会把 UAC 语义做丢 |
| 5 | `gateway/router.py` | 并发 + 分布式状态 | 1,188 行；`asyncio.Lock` 4 处；`key_ring.py` 343（轮转）、`cache.py` 429、`budget_reserve.py`、`circuit_breaker.py`、`coalescer.py`（请求合并） | 进程内锁 + Redis 预算双写；迁到 Go 后多实例下的合并/预算/熔断一致性要重新证明 |
| 6 | `queue/worker.py` + `idempotency.py` | Redis Lua + 消费组 | `worker.py` 1,018；`idempotency.py` 449 里 6 处 `redis.eval`；`takeover_job.py` 711；`heartbeat.py` 215 | 幂等与接管语义写在 Lua 里；`eval` 脚本一改就对不上，且 `asyncio.create_task` 10 处的后台任务生命周期要重做 |
| 7 | `memory/service.py` | 双向量后端 + 异步整合 | 1,461 行；`pymilvus` 5 处/4 文件；`consolidator.py` 216、`summarizer.py`、`backfill.py` 后台任务 | pg 与 milvus 两条路径的排序/召回可能不一致，对拍要覆盖两个后端 |
| 8 | `shadow/manager.py` | 有状态 + 文件系统 | 1,451 行 + `worktree.py` 699；13 条 `/v1/internal/shadow/*` 路由 | git worktree 是外部有状态资源，Go 侧不能靠「无状态函数」实现；异常路径会留下脏 worktree |
| 9 | `tools` 注册表 | 动态特性（`getattr` 派发） | `getattr` 调用：agent 141 处、tools 51 处、memory 36、providers 25、api 25、gateway 19；`tools` 里 2 处模块级 `__getattr__` | 工具按名字动态解析，Go 需要显式注册表 + 反射边界；漏一个工具就是运行期 500，编译期发现不了 |
| 10 | `agent/tool_policy.py` ↔ `tools/registry.py` | 跨包双向耦合 | agent→tools 顶层 12 + 惰性 50；tools→agent 顶层 2 + 惰性 21 | SCC 的核心环；不拆接缝无法定顺序（见 2.3-C1） |
| 11 | `plugins/extensions.py` | Python 动态加载（无 Go 对端） | `plugins/extensions.py:100-103` `importlib.util.spec_from_file_location(...)` + `module_from_spec` | 「插件 = 任意 Python 文件」这个模型 Go 无法平移，必须重新定义插件契约 |
| 12 | `api` 的 pydantic 契约 | 动态类型/校验语义 | `fastapi` 33、`pydantic` 17 处；`api/knowledge.py` 19 条路由、`api/memory.py` 16 条 | 别名、默认值、`Optional` 与 `null` 的区别、校验错误 JSON 结构都是对外契约，Go struct 不会自动等价 |
| 13 | `queue`/`backends`/`shadow` 的 `to_thread` 假设 | 隐式线程池语义 | `asyncio.to_thread`：backends 26、api 9、shadow 6、tools 6、agent 5；`ThreadPoolExecutor` 1（tools） | Python 侧靠「有限线程池 + GIL」隐式限流；Go 里 goroutine 无上限，删掉这层会出现无界并发/文件句柄耗尽 |
| 14 | `knowledge/crypto.py` + `media/s3_store.py` | 跨语言数据格式 | `knowledge/crypto.py` 用 `cryptography`；`requirements.txt:27` 注明与 Go `internal/settings` 同构；`boto3` 签名 | 密钥/签名格式跨语言必须逐字节一致，错一个 padding 就全量数据不可读 |

> 关于「依赖 GIL 假设」：全仓**没有**直接操作 GIL 或 `gc` 模块的代码（`agent` 里 119 处 `gc.` 全部是 `import ... as gc` 的 git_checkpoint 别名，见 `agent/checkpoint_hooks.py:14`、`checkpoint_maintenance.py:55`）。真实风险是**隐式单线程假设**：#13 的线程池、#4 的 daemon 线程、以及 `redis_client.py:19`（`_redis_lock = asyncio.Lock()`）、`db.py:20`（`_pool`）这类「模块级单例 + 事件循环内锁」——迁到 Go 后必须换成真正跨 goroutine 的同步原语，不能照抄。

---

## 5. 需要同时修订 `06-python.md` 的三处

1. **完成定义第 4/5 条**：「Python 侧该目录删除」+「不存在两边都活着的中间态」与依赖图冲突（E1）。建议改为「Go 上线 + Python 侧改为薄转发；全部调用方迁完后统一删空壳」，并把「可删门禁」写成显式判据（2.3 末段）。
2. **迁移顺序表**：补 `gateway`/`observability`/`isolation`/`middleware` 等上游单元，把 SCC-5 标成「成组推进」，并把 `subagent` 提到 `tools`/`agent` 之前（E3/E4/E7/E9）。
3. **前置条件**：增加「平台层 + `main.py` 装配层解耦」为 P6 的 P0，否则 8 个步骤里有 7 步不满足自己的验收（E8）。

复核方式：`python-engine/app` 全量 AST 解析（386 文件），对每个 `Import`/`ImportFrom` 记录是否位于函数体内（惰性）与是否位于 `if TYPE_CHECKING:` 块，按 `app.<包>` 前缀归并；表内所有数字均可由 `grep -rn 'from app\.<包>' python-engine/app/<源包>` 复现。

---

## 起点修正（P6 实操后的结论，2026-12-09）

按 `§2.3` 走了几步后发现两处判断需要改：

### A2「平台层 22 个根模块 → Go」作为独立步骤不成立

`redis_keys`(4 行)、`envmode`(14 行)、`audit_log`(4 行) 这类根模块是**Python 进程内的
工具函数**，Go 侧没有也不需要对应物——Go 有自己的 key 前缀、环境判断、时间格式。
单独"迁移"它们只是把 30 行代码复制到 Go，没有任何调用方。

它们只有在**业务代码迁走之后**才自然消失。所以平台层不做独立步骤，随各子系统一起走。

### B1 `observability` 在 Go 侧已经存在

`internal/monitor/metrics.go`（Prometheus）、`trace.go`、`internal/api/admin.go:46` 的
`GET /metrics`、`middleware.go` 的 `trace_id` 注入，全部就位。Python 的 `observability`
是引擎进程自己的，随引擎代码迁移自动被替代，同样不需要独立步骤。

### 真正的第一块：`isolation`（B9 提前）

理由三条，都可复核：

1. **闭包 0**：`isolation/*.py` 只 `from app.isolation import ...`，不引用任何兄弟包
2. **对外接口窄**：外部只有 4 个点，用到 `configured_level` / `downgrade_allowed` /
   `resolve_level` / `attach_job` / `egress_capability` 五个名字
3. **Go 收益最大**：4958 行里 258 处 `ctypes`，全是 Job Object / 令牌 / ACL 的 Win32 封装

相比之下 `gateway` 的 `key_ring.py` 虽然只有 343 行、看起来很像起点，但它
`from app.knowledge.crypto import decrypt_secret` —— 依赖 SCC-5 成员，切不开。

### 已完成：`internal/isolation` 的 Job Object 层

对应 `win.py` 的 `ResourceLimits` + `JobObject`（约 70 行 Python → 230 行 Go）：

```go
limits := isolation.DefaultLimits()      // 512MiB / 60s / 16 进程，与源实现逐字一致
job, err := isolation.OpenJob(limits)
job.Assign(pid)                          // PROCESS_SET_QUOTA | PROCESS_TERMINATE
job.Close()                              // KILL_ON_JOB_CLOSE：作业内的进程全部被杀
```

验证方式是真起子进程：`ping -n 30` 收进作业 → `Close` → `Wait` 必须返回
（不返回就说明 KILL_ON_JOB_CLOSE 没生效）。实测 0.02s 通过。

**下一步**（按依赖顺序）：`win.py` 剩余部分（完整性级别、AppContainer、ACL）→
`win_token.py`（621 行令牌操作）→ `win_launch.py`（1130 行进程创建）→ 最后才是
`__init__.py` 的决策层。
