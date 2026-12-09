# P6 剩余未覆盖清单

> 第 202 轮重新对账。方法：**文件级行数比值**（Python 行数 vs Go 非测试行数），
> 而不是符号名匹配。
>
> 第 142 轮那份用符号名匹配，假阳性太多（类名、方法与函数在 Go 里用法不同）；
> 且漏掉了两个整包（`hooks` / `skill`）——它们不在任何 Python 类的名下。
> 行数比值能直接暴露「这个包的 Go 侧是不是空的」。

## 结论

**22 个 Python 目录里有 20 个的纯逻辑层已完成**，剩下的是：

1. `skill/`（2 026 行）—— **整包未迁**，当前最大缺口
2. 各包的装配/编排层 —— 需要真实 Redis / DB / 子进程才能验证

## 一、按目录的实测覆盖（第 202 轮）

| 包 | Python | Go（非测试） | 比值 | 判断 |
|---|---|---|---|---|
| **skill** | **2 026** | **0** | **0.00** | **整包缺失** |
| queue | 3 629 | 1 705 | 0.47 | 编排层需 Redis |
| mcp | 2 077 | 1 331 | 0.64 | 传输层需 I/O |
| memory | 5 831 | 4 218 | 0.72 | 服务层需 DB |
| agent | 24 017 | 19 627 | 0.82 | 运行时装配需 DB |
| hooks | 1 531 | 1 270 | 0.83 | 执行器需子进程 |
| subagent | 5 012 | 5 070 | 1.01 | ✅ |
| tools | 14 657 | 14 908 | 1.02 | ✅ |
| observability | 569 | 610 | 1.07 | ✅ |
| knowledge | 1 982 | 2 881 | 1.45 | ✅ |
| gateway | 3 703 | 5 694 | 1.54 | ✅ |
| providers | 2 104 | 3 269 | 1.55 | ✅ |
| plugins | 2 341 | 3 726 | 1.59 | ✅ |
| backends | 1 348 | 2 345 | 1.74 | ✅ |
| isolation | 4 969 | 9 352 | 1.88 | ✅ |
| api | 9 666 | 56 687 | 5.86 | ✅ Go 网关为原生实现 |

比值 ≥ 1.0 表示 Go 侧代码量不少于 Python（Go 更啰嗦属正常）。
比值 < 0.8 且差距大的，都是**需要真实外部系统**的部分。

## 二、真正可做的纯逻辑（按价值排序）

| 文件 | 行数 | 内容 | 依赖 |
|---|---|---|---|
| `skill/manager.py` | 772 | 技能定义解析、作用域解析、前后端清单合并 | 零 |
| `skill/store.py` | 483 | 技能存储：路径安全、原子写、版本目录 | 文件系统（可用 tempdir） |
| `skill/skillmd.py` | 321 | SKILL.md 的 frontmatter 解析与校验 | 零 |
| `skill/upgrade.py` | 240 | 版本比较与升级决策 | 零 |
| `skill/generate.py` | 201 | 技能骨架生成 | 零 |

**`skill/` 的全部五个文件都是可测的纯逻辑**（`store.py` 只需 tempdir）。
合计 2 026 行，是当前单块价值最高的目标。

## 三、按设计不迁移（不计入缺口）

| 类别 | 文件 | 行数 | 理由 |
|---|---|---|---|
| HTTP 路由 | `api/*.py` 的 46 个 async 路由 | ~7 000 | Go 网关是原生实现，路由形状本就不同 |
| 进程装配 | `agent/runtime.py`、`agent/event_sink.py`、`isolation/win_launch.py`、`isolation/win_token.py` | ~9 000 | 需要真实进程/令牌才能验证 |
| 外部传输 | `mcp/client.py` 传输层、`db_client.py` | ~1 500 | 需要真实 MCP 服务端 / 数据库 |
| 队列消费 | `queue/worker.py`、`watchdog_job.py` | ~1 400 | 需要真实 Redis Streams |
| 钩子执行 | `hooks/runner.py` | 456 | 需要真实子进程 / HTTP |
| Git 编排 | `agent/git_checkpoint.py` 的 snapshot/restore 主体 | ~1 500 | 需要真实 git 仓库 |

## 四、已确认完成但曾被误报为缺口的

第 141 轮与第 187 轮都因**符号名匹配的假阳性**浪费过一次工作量
（先写了 400 / 700 行才发现重复）。以下均为**已完整迁移**，勿再重做：

- `subagent/store.py`（SQL 常量 → `Subagent*SQL`）
- `isolation_policy.py`（常量 → Go 集合变量）
- `observability/genai.py` / `tool_spans.py` / `trace_context.py` / `tracing.py`
- `isolation/elevated_protocol.py` → `helper_protocol.go`
- `tools/tool_outcome.py` / `goal_context.py` / `tool_change_notice.py`
- `shadow/paths.py` → `shadowpaths.go`
- `backends/protocol.py` → `internal/backends/protocol.go`
- `subagent/receipts.py` → `receipts.go`
- `plugins/extensions.py` → `extensions.go`
- `subagent/scheduler.py` → `scheduler.go`
- `observability/metrics.py` → `metrics.go`
- `agent/prompt_sections.py` → `promptsections.go`
- `agent/history_writer.py` → `historywriter.go`
- `crash_forensics.py` → `crashforensics.go`
- `subagent/suspension.py` → `suspension.go`
- `queue/heartbeat.py` / `queue/takeover_job.py` / `queue/idempotency.py` → 已迁
- `hooks/events.py` / `inject.py` / `audit.py` / `config.py` / `manager.py` → 已迁
- `mcp/client.py` 纯逻辑 / `mcp/oauth.py` / `mcp/credential_projection.py` → 已迁

## 五、后续轮次的路由

**唯一剩下的整包缺口是 `skill/`。** 建议顺序：

1. `skill/skillmd.py`(321) — frontmatter 解析，零依赖，先做
2. `skill/upgrade.py`(240) — 版本比较，零依赖
3. `skill/manager.py`(772) — 定义解析与清单合并
4. `skill/store.py`(483) — 路径安全与原子写（tempdir 可测）
5. `skill/generate.py`(201) — 骨架生成

完成 `skill/` 之后，**P6 的纯逻辑迁移就到底了**。

再往下的所有剩余代码都需要真实外部系统（Redis / PostgreSQL / 子进程 /
git 仓库 / MCP 服务端）才能验证。继续迁移只会增加**不可靠的面积**，
不会增加可信度。

## 六、一条方法上的硬规则

对账必须用**文件级行数比值**，不能只用符号名匹配。

理由：整包缺失时（`hooks` / `skill`）符号名扫描查不出任何东西——
Python 侧的函数名在 Go 侧根本不存在，而扫描输出只报「若干符号未找到」，
与「部分迁移」无法区分。行数比值 0.00 是一眼可见的。
