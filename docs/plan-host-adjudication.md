# #5 设计：Host 侧判定权（剩余四块）

> 状态：**设计待确认，未实施** · 分支 `faster` · 2026-12-08
> 前置已落地：`internal/evidence`（采集）、`internal/agentgoal`（判定 + Goal FSM），
> 两者已接在 `internal/api/submit_handler.go`（P1）。

## 一、现状（读代码确认过的，不要重复实现）

| 能力 | 位置 | 状态 |
|---|---|---|
| 工具事件归一化成证据（read / mutation / verification / unknown） | `internal/evidence/evidence.go` | 已有 |
| `UnverifiedMutations()`：改动之后没有成功验证跟随 | 同上 :192 | 已有 |
| 义务派生 + 判定（纯函数，不读模型写的状态） | `internal/agentgoal/verdict.go` `Evaluate` / `derive` / `judge` | 已有 |
| 跨轮目标 FSM、续跑上限、撞墙分轴 | `internal/agentgoal/goal.go` | 已有 |
| 每轮判定接线、`completion` 事件、`goal_incomplete` 留痕 | `submit_handler.go` ~:1224 | 已有 |
| 工具三态（ask/auto/yolo）、动作分级（read/write/delete/external） | `python-engine/app/agent/guards.py`、`tool_policy.py` | 已有 |
| **plan-mode** | 全仓零命中（Python / Go / 前端均无） | **缺** |

**关键结论**：判定权的「采集 + 判定」已有，缺的是**把判定结果变成强制力**。
现在未完成只是「留痕 + 续跑」，没有「拒绝收尾」；plan 相关则完全不存在。

## 二、四块缺口与设计

### P0 · 回合 verify 冻结（先做，纯 Go，风险最低）

**问题**：`UnverifiedMutations()` 非空只让回合判 Incomplete，但模型下一轮仍可继续
改文件而不验证 —— 判定被观测到，却没有约束力。

**设计**：
- 冻结点放在**回合边界**（`submitOnce` 返回前），不是工具调用时：不打断模型思考，
  只在「要宣告完成」时卡住。
- 判据复用现有 `evidence.UnverifiedMutations()`，不新增分类表。
- 冻结动作 = 拒绝 `Complete()`，并在续跑 prompt 里**显式列出**未验证的路径与
  期望的验证命令（`goalEnforcePromptFor` 已有通道，加一段）。
- **上限**：连续冻结次数达到 `DefaultVerifyFreezeRounds`（建议 2）即判 `Blocked`，
  理由如实写「改了 N 处，M 轮内未验证」，不再续跑烧 token。
- 边界：**只冻结 mutation 未验证**，不冻结纯问答、不冻结已取消/截断回合。

**验收**：单测 —— 改文件后无验证 ⇒ Incomplete；再一轮仍无 ⇒ Blocked；
改动后跑验证 ⇒ Completed 且不被冻结。

### P1 · 验收证据报告

**问题**：判定结果是内部结构 + 一条 notice 行，用户看不到「哪些义务凭什么判定」。

**设计**：新增 `agentgoal.AcceptanceReport`（由 `Report` 投影，纯函数）：

```
{
  "outcome": "completed|incomplete|blocked",
  "obligations": [{"id","verdict","reason"}],       // 来自 Finding
  "changes":     [{"target","verified","by"}],      // 来自 Records 配对
  "unverified":  ["path", ...],
  "frozen_rounds": 0
}
```

- 走**现有** `completion` 事件通道下发，不新开 SSE 事件类型（前端少一处分支）。
- 前端渲染成可折叠卡片；`unverified` 非空时必须显式展示，**不允许**把
  「未验证」渲染成「通过」。
- 落盘复用 `goal_incomplete` 同一条投影通道，刷新后仍可见。

**验收**：Go 单测投影正确；前端快照测试覆盖「有未验证项」的呈现。

### P2 · plan-mode 只读门

**问题**：planning 阶段没有任何只读约束，模型可以直接开工。

**设计**：
- 引入生命周期 `planmode.Phase`：`planning → awaiting_approval → executing → done`
  （参照项目 `internal/session/control/planlifecycle.go`，但**不照搬 epoch 全套**）。
- **状态归属**：phase 必须由 **host 持久化**（刷新不能丢），与 `tools_mode`
  相反 —— `tools_mode` 是前端实时状态、服务端不存储（见 guards.py 注释），
  两者不要混为一谈。
- 下发：随 `llm_config.plan_phase` 传给引擎（与 `tools_mode` 同一通道）。
- 执行：`guards.evaluate` 增加 `plan_phase` 参数，`planning` 阶段把
  `tool_level ∈ {write, delete, external}` 一律 `block`，只放行 read 与 `todo_write`。
- **yolo 不得覆盖 plan 门**：yolo 只关掉「ask 弹窗」，plan 是**独立的硬约束**。
  这是本设计里最容易被后人改错的一点，需在代码注释与测试里钉死。
- fail-closed：未知 phase 按 `planning` 处理。

**验收**：Python 单测 —— planning 下 write/delete/external 全 block、read 放行；
yolo + planning 仍然 block。

### P3 · 计划审批与修订 diff（最大，最后做）

**存储：Redis，不建 `plans` 表**（决策改为 2026-12-08，原写「存 PG 冷层」有事实错误 ——
`goal` 本身就在 Redis，见 `submit_handler.go:367` 的 `goalKeyPrefix` / `goalTTL`）。

理由：同属「host 判定权」的两个状态（`goal` 与 `plan`）应当同构，否则同一个模块里
两套生命周期、两套清理逻辑，早晚不一致。plan 的变更频率也支撑得起：一个会话同一
时刻只有一个在议的计划。

但**失效方向与 goal 相反**，这是本项最容易改错的一点：

| | `goal` | `plan` |
|---|---|---|
| Redis 读不到 | fail-soft：当作没有目标，重来 | **fail-closed**：当作没有已批准计划，拒绝 `executing` |
| 反着做的后果 | 无（最多重跑一轮） | 丢数据 = 旧授权自动复活 |

**设计要点**：
- `Plan` 记录：`plan_id` / `session_id` / `turn_id` / `revision` / `content` /
  `approved` / `epoch`，存 Redis hash `plan:{session_id}`（会话级唯一在议计划）。
- 审批必须是**原子 CAS**：`GET` + `SET` 两步在并发下会让「revision 不匹配即 409」
  失效（两个请求都读到旧 revision，都通过）。用 `Eval` 一条 Lua 完成
  「比较 revision → 写 approved → 递增 epoch」，返回码区分 404 / 409 / 成功。
- 审批 API：`POST /v1/conversations/{id}/plan/{plan_id}/decide`
  body `{revision, action: approve|reject}`；**revision 不匹配即 409**（防止批准的是旧稿）。
- **修订 diff**：计划被模型改写时，host 计算旧稿 vs 新稿 diff 返回前端确认 ——
  用户批准过的东西变了，必须重新同意。
- epoch：每次 approve 递增；executing 阶段的工具调用携带 epoch，
  **stale epoch 的调用被拒**（参照项目的 stale-call rejection）。

**验收**：审批 revision 竞态 409；改稿后旧 approval 失效；stale epoch 调用被拒。

## 三、实施顺序与依赖

```
P0 verify 冻结   ← 纯 Go，复用 evidence/agentgoal，1 处判定 + 1 处 prompt
P1 证据报告      ← 纯 Go + 前端展示，依赖 P0 的冻结状态
P2 plan 只读门   ← 跨 Go/Python，需要新增 plan_phase 协议
P3 计划审批      ← Go 存储 + API + 前端 + epoch，依赖 P2 的 phase 机
```

P0 是**唯一能立刻兑现「Agent 可信度」的最小切片**，建议单独提交、单独回归。

## 四、产品决策（已定 / 待定）

**已定**（2026-12-08）：

1. **P0 冻结上限 = 2 轮**。第一轮未验证判 `Incomplete` 并续跑、prompt 里列出待验路径；
   第二轮仍未验证即 `Blocked`，如实告知「改了 N 处，2 轮内未验证」，不再续跑烧 token。
2. **实施范围 = P0→P3 全部做完再合并**（不拆批）。这意味着合并前必须跑完整的
   三侧全量回归（Go 全量 + Python 全量 + 前端全量 + 门禁），不能只跑针对性用例。

**待定**（实施过程中按建议默认，如有异议再改）：

3. **P1 报告是否阻塞收尾**：建议只有 `incomplete` 阻塞，`completed` 不阻塞 ——
   报告是**披露**，不是额外闸门。
4. **P3 计划存储位置：Redis**（已定，2026-12-08）。与 `goal` 同构、同前缀风格、
   同 fail-soft/fail-closed 纪律；不建 `plans` 表、不加 migration。代价是 TTL 到期
   会丢授权 —— 因此 TTL 按「会话闲置」而非「24h」计，且读不到时 fail-closed
   （用户看到「计划已失效，请重新批准」，而不是静默继续执行）。

## 四之二、实施记录

- P0 起手点：`submit_handler.go:1326` 的 `goalEnforcePromptFor`（续跑 prompt 通道）、
  `evidence.UnverifiedMutations()`（判据）、`agentgoal`（判定层）。
- 冻结计数需跨轮存活：与 `Goal.RoundsUsed` 同样由 host 计数，模型不可写。

## 五、不做的事

- **不**把判定逻辑写进 Python 引擎：判定权在 host，引擎只能提交事实（I2 约束）。
- **不**新增第四种证据类型：`Kind` 保持四种取值，判定才可推理。
- **不**用模型写的 todo 清单去「证明」完成：清单只能收紧判定，不能构成完成依据。
