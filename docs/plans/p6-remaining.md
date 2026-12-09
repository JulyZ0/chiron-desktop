# P6 剩余未覆盖清单

> 第 142 轮对账结果。方法是：抽取 `python-engine/app/**/*.py` 的公开
> 函数与类名，在 `internal/**/*.go` 里按驼峰变形匹配。只比对**行为符号**
> （`def` / `class`），不比对常量——Go 侧常量命名习惯不同，按名匹配会
> 大量误报。

## 结论

228 个文件仍有未覆盖的行为符号。但**真正值得做的只有约 15 个**，
其余属于「按设计不迁移」或「需要真实进程/网络/DB 才能验证」。

## 一、按设计不迁移（不计入缺口）

| 类别 | 文件 | 行数 | 理由 |
|---|---|---|---|
| HTTP 路由 | `api/deps.py`、`api/knowledge.py`、`api/skills.py`、`api/memory.py`、`api/internal_subagent.py` | ~4 800 | Go 网关是原生实现，路由形状本来就与 FastAPI 不同 |
| 进程装配 | `agent/runtime.py`、`agent/event_sink.py`、`isolation/win_launch.py`、`isolation/win_token.py` | ~3 000 | 需要真实进程/令牌令牌才能验证 |
| 外部传输 | `mcp/client.py`、`mcp/oauth.py`、`db_client.py` | ~2 300 | 需要真实 MCP 服务端 / OAuth 提供方 / 数据库 |
| Git 操作 | `agent/git_checkpoint.py`、`shadow/worktree.py`、`shadow/manager.py` | ~5 300 | 需要真实 git 仓库与并发场景 |
| 队列/Redis | `queue/worker.py`、`queue/takeover_job.py`、`queue/heartbeat.py`、`run_registry.py` | ~1 900 | 需要真实 Redis |
| 技能存储 | `skill/store.py` | 483 | 需要真实文件系统与市场远端 |

## 二、真正可做的纯逻辑（按价值排序）

| 文件 | 行数 | 内容 | 依赖 |
|---|---|---|---|
| `subagent/scheduler.py` | 478 | 写调度器：写路径集合归一、**区间重叠检测**、并发上限 | 零 |
| `observability/metrics.py` | 1 250 | 指标定义：名称、类型、标签、分位数 | 零（定义层） |
| `plugins/extensions.py` | 375 | 租户能力解析、扩展装载报告 | 零 |
| `subagent/receipts.py` | 216 | 宿主回执：工作区快照与差异 | 零 |
| `backends/protocol.py` | 141 | 后端协议类型定义 | 零 |
| `shadow/paths.py` | 130 | 影子路径：安全段清洗、根校验 | 零 ✅ **已迁移** |
| `agent/prompt_sections.py` | 425 | 提示分段顺序与差异 | 部分已有 |
| `subagent/child_context.py` | 320 | 子代理上下文渲染 | 零 |
| `agent/history_writer.py` | 776 | 消息持久化与折叠投影 | 需 DB |
| `crash_forensics.py` | 489 | 崩溃取证报告 | 需文件系统 |
| `subagent/suspension.py` | 230 | 挂起与等待 | 需 DB |
| `agent/interactions.py` | 24 存量 | 交互状态机 | 需 Redis |
| `agent/checkpoint_maintenance.py` | 675 | 检查点 GC | 需 git |

## 三、已确认完成但按名匹配误报的

这些文件曾被认为有缺口，实际已完整迁移，只是 Go 侧命名不同：

- `subagent/store.py`（SQL 常量 → `Subagent*SQL`）
- `isolation_policy.py`（常量 → Go 集合变量）
- `observability/genai.py` / `tool_spans.py` / `trace_context.py` / `tracing.py`
- `isolation/elevated_protocol.py` → `helper_protocol.go` 早已完整覆盖
- `tools/tool_outcome.py` / `goal_context.py` / `tool_change_notice.py`

第 141 轮就因这一点白跑了一次（先写了 400 行才发现重复）。

## 四、后续轮次的路由

优先顺序（纯逻辑优先，行数小的先做）：

1. `shadow/paths.py` — ✅ 已完成（第 142 轮）
2. `backends/protocol.py` — 协议类型，141 行
3. `subagent/receipts.py` — 工作区快照，216 行
4. `plugins/extensions.py` — 租户能力，375 行
5. `subagent/scheduler.py` — 重叠检测，478 行
6. `observability/metrics.py` — 指标定义，1250 行
7. `agent/prompt_sections.py` — 提示分段（补余量）

超过上面这些之后，剩下的都需要真实外部系统才能验证。
继续迁移只会增加不可靠的面积，不会增加可信度。
