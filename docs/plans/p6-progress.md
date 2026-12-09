# P6 进度与可行性评估

> 2026-12-09。数据来自本会话 15 轮的实际迁移。

## 1. 已完成：`isolation` 子系统（第一个完整单元）

选它的理由见 `inventory-python.md` §「起点修正」：闭包 0、对外接口窄、258 处 ctypes。

### 已迁到 Go（`internal/isolation/`）

| Python | 行数 | Go | 覆盖 |
|---|---|---|---|
| `win.py` | 419 | ✅ 完整 | Job / 完整性级别 / AppContainer / 能力探测 |
| `win_token.py` | 621 | ✅ 完整 | 身份查询 / 受限令牌 / TargetToken / grant-revoke |
| `__init__.py` | 495 | ✅ 接口面 | Level / ResolveLevel / RequireOrRaise / Status / RevokeAll / 审计 |
| `win_launch.py` 桌面层 | ~200 | ✅ | SDDL / CreateDesktopW / EnsureDesktop |
| `win_launch.py` 启动 | ~290 | ✅ 核心 | CreateProcessAsUser / 环境块 / 特权 / 管道 |

**Go 侧：32 文件约 4200 行，94 个用例，Windows 与 Linux 双向编译。**

### 未迁（`isolation` 剩余约 2000 行 Python）

| 文件 | 行数 | 为什么还没做 |
|---|---|---|
| `win_launch.py` AppContainer 启动 | ~290 | 需要 `STARTUPINFOEX` + 属性列表 + `SECURITY_CAPABILITIES`，与已迁的 CreateProcessAsUser 路径同构但更复杂 |
| `win_launch.py` RestrictedSession | ~150 | 长命会话的管道与 stdin 管理 |
| `win_launch.py` helper 提权 | ~80 | 走已提权的助手进程，需要 Named Pipe IPC |
| `elevated_client/helper/protocol` | 826 | 提权助手全套：命名管道协议 + helper 进程 |
| `kiri.py` | 295 | 容器驱动，非 Windows 路径 |
| `container.py` | 276 | 容器封装，同上 |
| `_low_il_launcher.py` / `__main__.py` | 84 | Python 进程自降级入口，Go 侧由 `ApplyInChild` 直接实现 |

## 2. 实测数据点

- 本机三级隔离全部可用：`job=yes low_il=yes appcontainer=yes`
- `ResolveLevel()` → `isolation=low_il`
- AppContainer 配置文件可创建、可 `Derive` 复用同一 SID、可删除
- 受限令牌：`DISABLE_MAX_PRIVILEGE` 实测生效（`TokenElevated` 返回 false）
- 工作区可真实打上 `Low` 完整性标签并恢复成 `Medium`
- Job Object 用真子进程验证 `KILL_ON_JOB_CLOSE`

## 3. 三个真实缺陷（迁移过程中暴露的）

| # | 缺陷 | 后果 |
|---|---|---|
| 1 | `EnableLaunchPrivileges` fail-open | `AdjustTokenPrivileges` 在 `ERROR_NOT_ALL_ASSIGNED` 时返回成功，原先报"启用成功"而实际没有，直到 `CreateProcessAsUser` 报 err=5 才暴露 |
| 2 | `SECURITY_ATTRIBUTES.SecurityDescriptor` 用 `uintptr` | GC 看不到引用，安全描述符可能在 `CreateDesktopW` 前被回收 → 进程级崩溃 |
| 3 | `defer LocalFree` 提前释放描述符 | 同上，正在使用的内存被释放 |

第 2/3 条是同一类：**unsafe 代码里 GC 看不见的东西会在你看不见的时候消失**。

## 4. P6 整体的现实

| 项 | 数 |
|---|---|
| `python-engine/` 总计 | 402 文件，88 747 行 |
| 已完成 | 约 2 400 行（`isolation` 的主体） |
| 剩余 | 约 86 000 行 |

按本会话的速度（15 轮完成约 4 200 行 Go、覆盖 2 400 行 Python），**把 86 000 行全部迁完需要数百轮**。

更关键的约束不是速度，是 `inventory-python.md` 记的 **SCC-5**：`{agent, knowledge, memory, subagent, tools}` 五个包互为顶层 import，任何拓扑排序都不存在。切它之前必须先拆三处窄接缝（`tools.registry` ↔ `agent.tool_policy`、`tools.context` ↔ `agent.runtime`、`main.get_gateway` ↔ `core`/`providers`），而这三处接缝的拆解本身就需要 Go 侧先有 `gateway` 与 `providers` 的实现。

## 5. 建议的三条路径

### A. 只迁「边界清晰 + Go 收益明确」的子集（推荐）

目标是**让 Go 侧能独立承担边界职责**，不强求 Python 消失：

- ✅ 已做：`isolation`（沙箱）
- 下一个：`pricing`（2 文件 463 行，纯计算）、`trace`（2 文件 184 行）
- 再下去：`observability` 的 Go 对等（`internal/monitor` 已有，只差指标补齐）

收益：Go 侧不需要 Python 也能做沙箱、计费、追踪。Python 继续管 agent/LLM/知识库。

### B. 整体重写 `gateway` + `providers`（收益最大、风险最高）

LLM 调用路径全在 Python（`gateway/router.py` 1188 行 + `providers/` 11 个）。迁过来意味着：

- Go 侧接管所有 LLM 请求
- Python 退化成"agent 编排 + 工具执行"
- 需要先解决 `key_ring` 依赖 `knowledge.crypto` 的问题（SCC 成员）

这一条能砍掉 86 000 行里的最大一块，但需要连续多轮且中途不能停。

### C. 维持现状，把 P6 标记为「长期工程」

`isolation` 已迁完，作为"Python 边界职责可以用 Go 重写"的完整证明。其余按需推进。

## 6. 需要用户决定的事

1. 选 A / B / C 哪条路径
2. `isolation` 剩下的 2000 行（AppContainer 启动、持久会话、提权助手、容器驱动）要不要继续
3. 真正的沙箱启动验证需要管理员权限（会弹 UAC），要不要现在做
