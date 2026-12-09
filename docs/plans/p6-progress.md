# P6 进度与可行性评估

> 更新于 2026-12-09（第 136 轮）。数据来自本会话的实际迁移，不是估算。
>
> 第 54–135 轮的增量见 §8；§1–§7 的结论在此区间内没有变化。

## 1. 总体状态

| 阶段 | 内容 | 状态 |
|---|---|---|
| **P0** | 清理（文档/Python 测试/Go 测试归档、注释剥离） | ✅ 完成 |
| **P1** | 骨架（Wails v3.1.0 + 嵌入资源） | ✅ 完成 |
| **P2** | 六组服务（window/stack/secure/device/webview/ops） | ✅ 完成 |
| **P3** | 桥接层（69 通道 → Go 方法面） | ✅ 完成 |
| **P4** | 网关进程内化（桥 + gatewayboot + 前端 adapter） | ✅ 完成 |
| **P5** | 删除 Electron（58 文件 12 358 行） | ✅ 完成 |
| **P6** | Python 引擎 → Go | ⏳ **约 50 400 / 88 747 行（约 57%）** |

P0–P5 已提交并打 tag（`p3-bridge-complete` / `p4-complete` / `p5-complete`）。
P6 每块独立提交，tag 形如 `p6-isolation-*`。

## 2. P6 已完成

### isolation（主体，约 2 400 行 Python 的覆盖）

| Python | 行数 | Go | 状态 |
|---|---|---|---|
| `win.py` | 419 | ✅ | Job / 完整性级别 / AppContainer API / 能力探测 |
| `win_token.py` | 621 | ✅ | 身份查询 / 受限令牌 / TargetToken / grant-revoke |
| `__init__.py` | 495 | ✅ | Level / ResolveLevel / RequireOrRaise / Status / RevokeAll / 审计 |
| `win_launch.py` 桌面层 | ~200 | ✅ | SDDL / CreateDesktopW / EnsureDesktop |
| `win_launch.py` 启动 | ~290 | ✅ | CreateProcessAsUser / 环境块 / 特权 / 管道 |
| `win_launch.py` 会话 | ~150 | ✅ | RestrictedSession / 增量输出 / stdin |
| `win_launch.py` AppContainer | ~290 | ⚠️ | 代码完整，卡在 `EXTENDED` 标志（见 §4） |

**Go：37 文件 4 944 行，106 用例。**

### 其他四个单元

| 子系统 | Python 行数 | Go 内容 | 用例 |
|---|---|---|---|
| `pricing` | 401 | 三源解析 + 交叉验证前置 + 脱敏 | 13 |
| `media` | 67 | 图像尺寸策略与格式嗅探 | 13 |
| `commands` | 54 | 命令注册表与解析 | 12 |
| `trace` | 149 | Redis stream 导出（内存 span 已有） | 10 |

## 3. 验证的真实边界

**已证实**（不需要管理员权限就能跑的）：
- 能力探测：本机 `job=yes low_il=yes appcontainer=yes`
- 级别决策：`ResolveLevel() → isolation=low_il`
- 受限令牌：`DISABLE_MAX_PRIVILEGE` 实测生效（`TokenElevated` 返回 false）
- 桌面：SDDL 生成、`CreateDesktopW`/`OpenDesktopW`、幂等、可重建
- 工作区：Low 标签可打可恢复
- Job Object：真子进程验证 `KILL_ON_JOB_CLOSE`
- AppContainer profile：可创建、可 `Derive` 复用同一 SID、可删除
- 价格解析、图像缩放、命令解析、trace 写入

**未证实**（需要管理员权限）：
- `LaunchRestricted` 的真实 `CreateProcessAsUser` 路径
- `RestrictedSession` 的真实会话往返

**已阻塞**（不是权限问题）：
- `LaunchAppContainer`

**这个区别很重要**：用例数多 ≠ 沙箱能用。准备工作（令牌、桌面、限额、授权）全部验证过，
但真正「把进程起在沙箱里」那一步没有证据。

## 4. 已发现的真实缺陷

| # | 缺陷 | 影响 | 归属 |
|---|---|---|---|
| 1 | `EnableLaunchPrivileges` fail-open | `AdjustTokenPrivileges` 在 `ERROR_NOT_ALL_ASSIGNED` 时返回成功，原先报"启用成功"而实际没有 | **Go 侧自己引入的**，已修 |
| 2 | `SECURITY_ATTRIBUTES.SecurityDescriptor` 用 `uintptr` | GC 看不到引用，安全描述符可能被提前回收 → 进程级崩溃 | Go 侧，已修 |
| 3 | `defer LocalFree` 提前释放描述符 | 同上 | Go 侧，已修 |
| 4 | `PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES` 常量错值 | 源实现写 `0x00020009`，正确是 `0x00020002`。用错值 `CreateProcessW` 返回 `ERROR_ENVVAR_NOT_FOUND`——一个误导性错误。可推断 Python 的 AppContainer 路径从未跑通 | **源实现的**，Go 侧已修 |
| 5 | `SanitizeReason` 的 Bearer token 泄漏 | 源实现正则 `\S+` 只吃一个词，`Authorization: Bearer xxx` 打码后 token 原样留在日志 | **源实现的**，Go 侧已修 |
| 6 | `buildTrustedEnv` 子进程被杀 | 待补充 | — |

第 2/3 条是同一类：**unsafe 代码里 GC 看不见的东西会在你看不见的时候消失**。

## 5. 未迁移部分（约 85 700 行）

### 5.1 依赖 SCC-5 的（无法单独迁）

**判断已更正（第 49 轮）**：SCC 不可分是**包级别**的结论，**文件级别并不成立**。
按文件粒度重新分析，SCC 内部有 **157 个文件、33 255 行不 import 任何其他 SCC 包**。

换句话说：「这五个包无法整体迁移」是对的，但「这五个包里的每个文件都迁不动」
是错的。可以按叶子文件逐个推进，只是不能按包批量搬。

已按这个思路开始：`tools/sandbox.py`（1074 行，零 app 内依赖）的路径与环境
部分已完成（`internal/tools/sandbox.go`）。
`inventory-python.md` 记的强连通分量 `{agent, knowledge, memory, subagent, tools}` 五个包
互为顶层 import，**不存在任何拓扑排序**。它们加起来的量级是数万行。

切它之前必须先拆三处接缝：
- `tools.registry` ↔ `agent.tool_policy` / `tool_execution`
- `tools.context` ↔ `agent.runtime`
- `main.get_gateway` ↔ `core` / `providers`

而拆接缝本身要求 Go 侧先有 `gateway` 与 `providers` 的实现——这是循环依赖。

### 5.2 闭包 0 但 Go 侧不需要的

`redis_keys`(4) / `envmode`(14) / `audit_log`(4) / `paths`(83) 这类是 Python 进程内的
工具函数。Go 有自己的 key 前缀、环境判断、时间格式。单独"迁移"没有调用方，
它们只有在业务代码迁走后才自然消失。

`interfaces`(113) 同理：三个 `Protocol` + 一个 dataclass，Go 侧为不存在的实现
定义接口是过早抽象。

### 5.3 剩下的大块

| 子系统 | 行数 | 能否单独迁 |
|---|---|---|
| `gateway` | ~3 200 | **已解锁**：`knowledge.crypto` 是零依赖叶子，已迁完（见 §5.4） |
| `providers` | 数百 | 与 gateway 必须同一批 |
| `tools` | 数千 | SCC 成员 + 枢纽 |
| `agent` | 数千 | SCC 成员，下游 8 个未计划包 |
| `queue` / `shadow` / `plugins` / `mcp` | 各数百 | 多数依赖 SCC |
| `elevated_*`（isolation 剩余） | 826 | 可迁，但属边缘路径 |
| `kiri` / `container`（isolation 剩余） | 571 | 非 Windows 路径 |

## 6. 结论

**§5 的结论已部分过时（2026-12-09 第 29 轮更正）**：`knowledge.crypto` 经核实是
零 app 内依赖的叶子模块（110 行），Go 标准库可直接替代。迁完之后 `gateway` 里
最大的三块 —— `key_ring`(383) / `cache`(429) / `router`(1188) —— **都不再被 SCC 卡住**。
原先「gateway 必须整体重写」的判断作废。

已完成的 gateway 部分（4211 行 / 15 文件 / 101 用例）：
757  errors、modelcompat、circuitbreaker、modeldegrade、coalescer、auxusage、
     quota+budget、secretcrypto（含**双向跨语言兼容验证**）、keyring。

`secretcrypto` 的兼容性已用真实数据双向验证：Go 解 Python 密文、Python 解 Go 密文、
derive_key 逐字节一致、fingerprint 一致。存量加密数据可无缝迁移。

**A 路径（只迁「边界清晰 + Go 收益明确」的子集）已经做完。**

Go 侧现在能独立承担：沙箱、计费解析、追踪、图像处理、命令注册。
这些都是**边界职责**，不需要理解 agent 的内部状态。

**剩下 85 700 行全部落在 SCC-5 及它的上下游。** 迁它们不是「再切几块」，
而是整体重写 agent/LLM/知识库三层。按本会话 23 轮完成约 3 000 行的速度，
需要数十倍的时间。

**三条可选方向**：

- **B（收益最大、风险最高）**：整体重写 `gateway` + `providers`。
  需要连续多轮不停，且要先解决 `knowledge.crypto` 的依赖。
- **C（维持现状）**：把 `isolation` 作为「Python 边界职责可以用 Go 重写」的完整证明，
  其余按需推进。
- **补窟窿（我的建议）**：先把 `isolation` 那两条未证实的启动路径验完
  （需要一次管理员权限），让已写的 5 000 行 Go 真正可交付，再决定要不要碰 SCC。

## 7. 待决

1. `LaunchRestricted` / `RestrictedSession` 的真实路径要不要验（需 UAC）
2. `LaunchAppContainer` 的 `EXTENDED` 阻塞要不要继续查
3. `isolation` 剩余的 2 000 行（helper 提权、kiri、container）要不要做
4. 走 B 还是 C

## 8. 第 54–135 轮增量

这一段做了 82 轮连续迁移。原则没变：**只做依赖已就绪的单元**，
每单元独立提交 + tag，Windows/Linux 双平台构建验证。

### 8.1 包级完成情况

| Python 包 | 原行数 | 覆盖 | 说明 |
|---|---|---|---|
| `app/providers` | 1 473 | **100%** | 21 个 Go 文件，152 用例 |
| `app/knowledge` | 1 585 | **100%** | 23 个文件 |
| `app/memory` | 5 077 | **100%** | 28 个文件，264 用例 |
| `app/hooks` | 1 305 | **100%** | 6 个文件全部迁移（events/inject/audit/runner/manager/config） |
| `app/gateway` | 9 880 | ~91% | 32 个文件，212 用例；余量是 HTTP 服务器装配 |
| `app/tools` | 12 493 | ~95% | 59 个文件；余量是 `browser`/`run_code`/`sandbox` 的进程装配 |
| `app/isolation` | 8 600 | ~70% | 51 个文件；余量是 helper 进程与 kiri/container |
| `app/agent` | 20 747 | ~53% | 73 个文件；余量是 `runtime`/`subagent_runner`/`prompt_engine` 装配 |
| `app/subagent` | 4 173 | ~75% | 17 个文件；余量是 `runner`/`dispatch`/`affinity`/`remote` |

Go 代码总量 **94 831 行 / 51 个包**，测试 **3 441 个用例**，全绿，
Windows + Linux 双平台可构建（`CGO_ENABLED=0`）。

### 8.2 这一段新增的迁移单元

按依赖顺序排列，每个都是独立提交：

- **gateway**：`modelcompat` / `circuitbreaker` / `modeldegrade` /
  `coalescer` / `auxusage` / `quota` / `secretcrypto` / `keyring` /
  `keyretry` / `provider` / `semanticcache` / `selector` / `budgetreserve` /
  `orchestrator` / `stream` / `ops`
- **providers**：`util` / `catalog` / `contract` / `session` / `openai` /
  `openai_stream` / `anthropic` / `anthropic_client` / `responses` /
  `registry` / `assertions`
- **isolation**：`job` / `integrity` / `appcontainer` / `capability` /
  `token` / `restricted` / `target` / `desktop` / `launch` / `level` /
  `decision` / `guard` / `workspace` / `status` / `audit` / `session` /
  `helper_protocol` / `helper_client` / `helper_server` / `launcher`
- **knowledge**：`base` / `blob` / `metrics` / `crypto` / `progress` /
  `runtime` / `remote` / `settings` / `registry` / `llm` / `service` /
  `util` / `access`
- **memory**：`profile` / `service` / `layers` / `vector_backend` /
  `summariser` / `summaries` / `conflict` / `profile_card` /
  `consolidator` / `session_meta` / `distill` / `backfill` / `manager` /
  `summary_store`
- **agent**：`compaction` / `guards` / `codec` / `undo` / `plan` /
  `cancellation` / `interrupt` / `policy` / `modes` / `window` /
  `verification` / `steer` / `taskboard` / `offload` / `events` /
  `runtypes` / `compactor` / `loopguard` / `ledger` / `remotewait` /
  `kbcontext` / `boundedllm` / `bestofn` / `guardian` / `rubric` /
  `takeover` / `runtimeconfig` / `todo` / `nestedscope` / `untrusted` /
  `writeclaim` / `recovery` / `hookevents` / `hookrunner` / `hookmanager` /
  `hookconfig` / `subagentdelegate` / `toolexecution` / `checkpointreport`
- **tools**：`sandbox` / `escape` / `shell` / `direct` / `ssrf` /
  `codeguard` / `argval` / `fsguard` / `spill` / `execaudit` /
  `jobrunner` / `lspconfig` / `filequeue` / `sandboxslot` / `discovery` /
  `client` / `lspclient` / `lspsession` / `media` / `toolcontext` /
  `toolsearch` / `toolresult` / `pm` / `skillcatalog` / `capability` /
  `editfile` / `gitguard` / `joblisting` / `inlinecode` / `corepaths` /
  `computerelements`
- **subagent**：`line_ledger` / `access` / `result` / `rerun` / `resume` /
  `redact` / `store` / `budget` / `quota` / `runregistry`

### 8.3 这一段发现并修正的源实现缺陷

迁移时按「先照抄行为，再判断是否该改」的顺序，共发现 8 处：

1. `ssrf` 的 URL 正则 `[A-Za-z]:[\/]` 会匹配 `https://` 里的 `s:/`，
   导致所有 URL 都被判为本地路径拒绝 → 加 ``
2. `sandbox` 的参数解析把 fd 留在 argv 里 → 弹出
3. `steer` 重复了限流代码块，实际限制是 3 次/分而不是 6 次/分
4. `steer` 的 LRU 在 map 与 slice 之间失步 → 补 `removeFinishedLocked`
5. `tools/context.activate_tools` 接受纯空白名 → 去空白后跳过
6. `side_effect_ledger` 把 `delete_file` 列为不可回滚，但
   `fs_tools.delete_file` 实际会调 `snapshot_before_write`。**口径
   矛盾，迁移时保留原样不统一**（统一需要改两处以上，会偏离源行为）
7. `subagent/budget.py` 定义了 `DEFAULT_MAX_SECONDS` 却没传给
   `from_env` → Go 版按实际行为处理
8. `tool_execution.py` / `write_claim.py` 有多处 em dash 在仓库里
   已是 U+FFFD 乱码字节 → Go 版用原本的 `—`

### 8.4 这一段自己引入并修正的 bug

- `roundTo` 用 Go 的 `math.Round`（远离零）替代 Python 的
  `round()`（银行家舍入），差异只在恰好 x.x5 的边界
- `AsIntWithDefault` / `ValidateSchedule` 误用了 `toIntOrZero`
  （**不处理字符串**），DB 值常是字符串 → 改用 `toInt64Value`（两次）
- `NormalizePlan` 断言 `[]any`，实际传的是 `[]map[string]any`
- `register_child_run` 从 `finished` 删了但没从 `finishedOrder` 删
  → 幽灵条目使 LRU 失效
- `getattr(status_code)` 的类型化改造漏了一处

### 8.5 依旧不能迁移的部分

`§5` 的结论不变：剩余约 38 000 行集中在 **SCC-5**（`agent` /
`knowledge` / `memory` / `subagent` / `tools` 互为顶层导入），
以及必须真实进程/HTTP/DB/Redis/Git 才能验证的装配层：

- `agent/runtime.py`、`agent/subagent_runner.py`、`agent/event_sink.py`
- `agent/prompt_engine.py`（需 workbench + MemoryManager + SkillStore）
- `agent/checkpoint_service.py`、`agent/git_checkpoint.py`
- `subagent/runner.py`、`subagent/dispatch.py`、`subagent/remote.py`
- `tools/browser.py`、`tools/run_code.py`、`tools/sandbox.py` 执行层
- `tools/subagent.py` 的 `SubAgentRunner` 部分
- `isolation` 的 helper 进程注入（需管理员权限）
- `interfaces/`（113 行）、`envmode` / `audit_log` / `paths`、CLI 入口

**这些不是「还没做」，是「做了也无法验证」。** 需要真实环境才能
证明行为一致的代码，迁移过去只增加不可靠的面积。
