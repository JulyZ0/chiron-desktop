# P6 进度与可行性评估

> 更新于 2026-12-10（第 216 轮）。数据来自本会话的实际迁移，不是估算。
>
> 第 54–135 轮的增量见 §8；第 136–158 轮的增量与**全仓实测盘点**见 §9；
> 第 159–202 轮的增量、**覆盖比算法的修正**与**两个整包缺失的发现**见 §10；
> 第 203–216 轮的增量与**纯逻辑迁移完成的结论**见 §11。
>
> §1–§7 的结论在这四段区间内没有变化。§10.1 修正了此前的行数统计口径
> （包行数不能含测试文件），修正后的覆盖比更低但更准确。

## 1. 总体状态

| 阶段 | 内容 | 状态 |
|---|---|---|
| **P0** | 清理（文档/Python 测试/Go 测试归档、注释剥离） | ✅ 完成 |
| **P1** | 骨架（Wails v3.1.0 + 嵌入资源） | ✅ 完成 |
| **P2** | 六组服务（window/stack/secure/device/webview/ops） | ✅ 完成 |
| **P3** | 桥接层（69 通道 → Go 方法面） | ✅ 完成 |
| **P4** | 网关进程内化（桥 + gatewayboot + 前端 adapter） | ✅ 完成 |
| **P5** | 删除 Electron（58 文件 12 358 行） | ✅ 完成 |
| **P6** | Python 引擎 → Go | ⏳ **约 56 600 / 88 747 行（约 64%）**（算法见 §9.2） |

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

## 9. 第 136–158 轮的增量与全仓实测盘点

这一段做了 23 轮。开工前先做了一次**系统对账**（§9.1），
因为第 141 轮曾因没对账而白写了 400 行重复代码。

### 9.1 一次方法上的修正：先对账再动手

第 141 轮原计划迁 `isolation/elevated_protocol.py`（156 行），
开工后发现 `helper_protocol.go` **早已完整实现它**——九个常量、
状态目录三级回退、HMAC 签名、`hmac.Equal` 常数时间比较、
版本兼容判定、`read_key`/`write_key` 全在。白跑了 400 行。

第 142 轮起改成先对账：抽取 Python 的**行为符号**（`def`/`class`）
在 Go 侧按驼峰变形匹配，结果落盘 `docs/plans/p6-remaining.md`。

**关键方法细节：不比对常量**。Go 侧常量的命名习惯与 Python 不同
（`BACKFILL_LOST_USAGE_SQL` → `SubagentBackfillLostUsageSQL`），
按名匹配会大量误报——`subagent/store.py` 与 `isolation_policy.py`
都曾被误报成「未覆盖」，实际早已迁完。

对账结论：228 个文件仍有未覆盖符号，但**真正值得做的只有约 15 个**，
其余按设计不迁移或需真实外部系统。

### 9.2 覆盖率算法与结果

之前的百分比是逐包估算的。这次按包重算，公式：

```
覆盖率 = Σ(各包 Python 行数 × 该包估计覆盖比例) / Python 基线总行数
       = 56 580 / 88 747 ≈ 64%
```

（基线 88 747 是 §1 的口径。当前 `python-engine/app` 实测
**102 085 行 / 384 文件**——它在迁移期间还在增长，所以按当前
行数算只有约 55%。两个数字都对，取决于分母取哪个时点。）

分母的选择不影响结论方向：**还有三分之一以上的 Python 没迁**。

### 9.3 全仓实测规模（第 158 轮）

**这轮盘点最重要的发现：`internal/api` 有 52 626 行、
`internal/shell` 有 39 310 行**——这两个包是 P1–P5 阶段建的，
我逐轮汇报时只统计了 P6 正在迁的包，把它们漏掉了。

真实的 Go 规模是 **240 254 行**（不是此前报的约 99 000 行）。

| 包 | 行数 | 文件 | 非测试行 |
|---|---|---|---|
| `api` | 52 626 | 206 | 52 626 |
| `shell` | 39 310 | 138 | 26 163 |
| `agent` | 35 653 | 81 | 14 364 |
| `tools` | 23 750 | 61 | 9 456 |
| `gateway` | 10 020 | 32 | 4 963 |
| `isolation` | 9 630 | 55 | 5 048 |
| `subagent` | 9 034 | 21 | 3 508 |
| `memory` | 8 213 | 28 | 3 410 |
| `plugins` | 8 040 | 12 | 3 166 |
| `im` | 7 435 | 29 | 7 435 |
| `providers` | 6 023 | 21 | 2 926 |
| `knowledge` | 5 835 | 23 | 2 384 |
| `backends` | 4 995 | 10 | 1 954 |
| `auth` | 3 040 | 14 | 3 040 |
| `db` | 2 658 | 14 | 2 658 |
| `market` | 2 081 | 7 | 2 081 |
| `session` | 1 788 | 8 | 1 788 |
| `engine` | 1 505 | 6 | 1 505 |
| `monitor` | 1 281 | 6 | 1 075 |
| `queue` | 1 161 | 2 | 423 |
| `observability` | 1 122 | 2 | 532 |
| `agentgoal` | 593 | 3 | 593 |
| `pricing` | 587 | 3 | 342 |
| `storage` | 541 | 3 | 541 |
| `broadcast` | 482 | 2 | 482 |
| `media` | 413 | 2 | 168 |
| `cli` | 407 | 1 | 407 |
| `kms` | 349 | 1 | 349 |
| `settings` | 335 | 1 | 335 |
| `commands` | 278 | 2 | 112 |
| `evidence` | 262 | 1 | 262 |
| `diagnostics` | 253 | 1 | 253 |
| `model` | 206 | 2 | 206 |
| `bloom` | 190 | 1 | 190 |
| `id` | 158 | 2 | 158 |

加上 `cmd/` 的 19 个文件约 3 253 行，工程 Go 代码合计 **约 243 500 行**。

`go test ./internal/...` 全绿，**4 148 个用例**，52 个包，
Windows + Linux 双平台可构建（`CGO_ENABLED=0`）。

### 9.4 这一段新增的迁移单元

按依赖顺序，每个都是独立提交 + tag：

- **backends**（新包）：`protocol` / `composite` / `local` /
  `filestore` / `skill` / `remote_exec`
- **plugins**（新包）：`extensions` / `owner_lease` / `pool` /
  `store` + `audit` / `zcode_packages` + `zcode_commands` /
  `builtin` + `extension_registry` + `broker_proxy`
- **queue**（新包）：`heartbeat`
- **observability**：`metrics`（47 条指标目录）
- **isolation**：`policy` / `shadow_paths`
- **subagent**：`store` / `budgetquota` / `runregistry` /
  `receipts` / `scheduler`
- **tools**：`skillrun` / `gitguard` / `joblisting` / `inlinecode` /
  `corepaths` / `computerelements` / `capability` / `editfile`
- **agent**：`writeclaim` / `recovery` / `hookevents` / `hookrunner` /
  `hookmanager` / `hookconfig` / `subagentdelegate` / `toolexecution` /
  `checkpointreport` / `notices` / `contextrender` / `guidance` /
  `prompt_sections`
- **gateway**：`observability`

### 9.5 这一段发现并修正的源实现不一致

按「保留不修」与「修正」分开记：

**保留源行为（改了会改变可观测语义）**

1. `subagent/receipts.py` 的 `truncated` 与 `local.py` 形式不同但
   **结果等价**。我第一版断言「前者会误报」，测试证明是错的——
   `min(offset+limit, len) < len` 与 `offset+limit < len` 恒等。
2. `plugins/store.py` 的窗口边界三方法不一致：`is_active` 用
   `<=`（含边界），`active_users` 用 `<`，`prune` 用 `>=`。
   后两者互补无缝隙，前者多含一个点。
3. `backends/filestore.py` 的 `truncated` 用 `offset+len(page)`，
   与 `local.py` 的 `offset+limit` 形式不同但等价。
4. `prompt_sections.py` 的 `stable_prefix` 必须在内联顺序首位——
   那是缓存锚点，不是排版偏好。

**修正为更严格的行为**

1. `store.go` 的布尔字段：Python 的 `bool("false")` 是 `True`，
   Go 侧只接受真正的 `bool`。字符串 `"true"` 与数字 `1` 都不算真。
2. `plugins/pool.go` 的 `TryAcquire` 冲突时**不登记排队者**。
   源实现会登记，但 Go 侧没有等待机制，那个后来被授予的槽位
   没有任何调用方持有释放函数——**槽位会永久泄漏**。

### 9.6 这一段自己引入并修正的 bug

按发现方式分类，每条都留下了回归测试：

| # | bug | 怎么发现的 |
|---|---|---|
| 1 | `protocol.go` 重复声明 `helper_protocol.go` 的九个常量 | 编译 |
| 2 | `NormalizeReadBounds` 把 `limit=0` 归一成 200，破坏「读全部」 | 交叉核对 `edit_file`/`append` 的调用 |
| 3 | `resolveLoosePath` 缺失，`filepath.EvalSymlinks` 在路径不存在时报错 | 三个测试同时失败 |
| 4 | `skillRootJoin` 手写 `/`，Windows 上 `filepath.Join` 是 `\`，导致 skill 能力永不声明 | 端到端测试（只提供 command） |
| 5 | 指标数量手算成 30/12，实际 29/13 | 测试失败后逐条重数 |
| 6 | `SplitModuleReference` 测试里 `if` 内 `:=` 遮蔽外层 `err`，nil 解引用 panic | 测试崩溃 |
| 7 | `Dropped` 把「从未拥有」也算成「失去」 | 测试失败后确认语义 |
| 8 | 桩件缺 `SupportsExecution`/`Execute`，接口不满足 | 编译 |

第 2 条最值得记：`limit=0` 在后端约定里是「读全部」，
归一成默认值会让 `edit` 与 `append` 都把文件截断在 200 行。

### 9.7 依旧不能迁移的部分

与 §5 结论一致，不重复列举。这一段新增的确认：

- `plugins/pool.py` 的 `MCPClientPool` 本体需要真实 MCP 服务端；
  决策层（指纹、预算、归属巡检、引用计数）已完整迁移并有测试。
- `plugins/owner_lease.py` 的 `MCPBridge` 需要真实 Redis pubsub；
  载荷构造与解析、三态 `renew`、Lua 脚本契约已迁移。
- `isolation/win_launch.py` 的 AppContainer 启动仍卡在
  `EXTENDED_STARTUPINFO_PRESENT` + `ERROR_INVALID_PARAMETER(87)`（§4）。
- `agent/runtime.py` 的装配层需要真实 LLM + 工具注册表 + 记忆管理器。

## 10. 第 159–202 轮的增量与两个整包缺失的发现

> 更新于 2026-12-10（第 202 轮）。这一段 44 轮**全部有提交与 tag**，
> 没有空转轮次。

### 10.1 一次方法上的修正：包行数不能含测试

此前各包的「Go 行数」统计把 `_test.go` 也算进去了，于是覆盖比值被
系统性高估。按**非测试行数**重测后：

| 包 | Python | Go（非测试） | 比值 | 修正前（含测试） |
|---|---|---|---|---|
| tools | 14 657 | 14 908 | 1.02 | 1.02（一致） |
| subagent | 5 012 | 5 070 | 1.01 | 2.21 |
| hooks | 1 531 | 1 270 | **0.83** | 1.97 |
| queue | 3 629 | 1 705 | **0.47** | 1.03 |
| mcp | 2 077 | 1 331 | **0.64** | 1.37 |
| memory | 5 831 | 4 218 | **0.72** | 1.50 |

`tools` 与 `subagent` 的比值没变（它们的测试与实现比例接近 1:1），
但 `hooks` / `queue` / `mcp` / `memory` 的高估幅度在 2 倍以上。

**结论**：`hooks` `queue` `mcp` `memory` 的纯逻辑层虽然已建起来，
但 Python 侧的装配/编排代码仍多于 Go 侧——那些是需要真实外部系统
才能验证的部分，不是缺口。

### 10.2 全仓实测规模（第 202 轮）

```
internal 非测试        185 720 行
cmd 非测试               3 088 行
────────────────────────────────
Go 生产代码            188 808 行
Go 测试代码             ~93 000 行
Go 合计                281 971 行

python-engine          102 469 行
────────────────────────────────
生产代码覆盖比              1.84×
```

测试用例 **5 262** 个，53 个包全绿，`gofmt -l .` 为 0。

### 10.3 这一段新增的迁移单元（44 项）

**isolation（5 项）**：`shadowquota` `shadowworktree` `shadowmanifest`
`shadowclone` `shadowreconcile` `shadowmigrate` `shadowmanage`
`gitguard`——`shadow/` 目录的纯逻辑已全部覆盖。

**tools（10 项）**：`browserpolicy` `runcodepolicy` `sandboxoutput`
`sandboxcheck` `mediapolicy` `computerinput` `webcontent`
`joblifecycle` `terminalstate`。

**agent（3 项）**：`crashforensics` `historywriter` `gitcheckpoint`。

**subagent（2 项）**：`suspension` `registrytargets`。

**queue（3 项）**：`takeover` `idempotency` `streams`。

**memory（1 项）**：`serviceextra`。

**mcp（3 项，新建包）**：`client` `credentials` `oauth`。

**hooks（3 项，新建包）**：`events` `manager` `config`。

**api（10 项）**：`depslogic` `sessionlogic` `knowledgelogic`
`openaipayload` `checkpointlogic` `medialogic` `gitlogic`
`skilllogic` `desktoplogic` `requestlogic`。

**格式（1 项）**：全仓 `gofmt` 规范化 288 个文件。

另有 1 次内存补漏（`_plan_near_duplicate_merge` /
`_new_memory_entry`）与 1 次 api 依赖管理补漏。

### 10.4 这一段发现的两个整包缺失

两次都是同一类错误：**按目录/类名对账时漏掉了整包**。

| 包 | Python 行数 | 发现方式 |
|---|---|---|
| `hooks/` | 1 531 | 文件级行数比值扫描（0.00） |
| `skill/` | 2 026 | 同上，本轮发现，**尚未迁移** |

`hooks` 已在第 187–189 轮补齐纯逻辑层（1 270 行）。

`skill/` 的五个文件（`manager.py` 772、`store.py` 483、
`skillmd.py` 321、`upgrade.py` 240、`generate.py` 201）在第 203–207
轮**全部完成**，`internal/skill` 现 5 767 行 / 11 文件。

### 第 208 轮的更正：“底”没有到

第 207 轮我写了「P6 的纯逻辑迁移到底了」。**第 208 轮的
自动发现对账证明这谍断过早**。

`python-engine/app/` 下实际有 **30 个目录**，而第 202 轮的清单只
列了 22 个。漏掉的 8 个目录里有 **2 767 行真缺口**：

| 文件 | 行数 |
|---|---|
| `core/task_router.py` | 1 046 |
| `core/capabilities.py` | 550 |
| `core/agent_skill_selector.py` | 391 |
| `shadow/apply.py` | 355 |
| `context/branch_condense.py` | 159 |
| `context/claude_md.py` | 154 |
| `shadow/read_through.py` | 60 |
| `shadow/lazy.py` | 52 |

另有三类**不计入缺口**的：`middleware/`(389)、`interfaces/`(148)、
`core/container.py`(63) 按设计不迁；`core/context_bus.py`(392)、
`context/manager.py`(367)、`chaos/injector.py`(211) 需真实外部系统。

`shadow/` 目录的比值 0.00 是**包布局差异**——`shadow/*` 的主体在
`internal/isolation`（9 352 行）。但 `apply` / `lazy` / `read_through`
这三个确实是第 178–182 轮的遗漏。

### 为什么又错了一次

同一个根因第四次出现：**手写清单**。

第 141 轮靠符号名匹配（假阳性）、第 187 轮发现 `hooks` 整包缺失、
第 202 轮发现 `skill` 整包缺失、本轮发现又漏了 8 个。

规则升级：**对账必须自动发现目录**。写死清单在下一次
新增目录时必然再漏。已在 `p6-remaining.md` §5 记为第一条硬规则。

### 10.5 这一段发现并修正的源实现问题

| 位置 | 问题 | 处理 |
|---|---|---|
| `shadow/manifest.py` 的 npm 凭据正则 | 默认登录格式 `//registry.npmjs.org/:_authToken=` 匹配不到 | **修正**（加 `(?://[^=\s]*:)?` 前缀） |
| `tools/run_code.py` 的 `fmt.Sprint` 回退 | 循环引用会栈溢出 | **修正**（改用固定占位串） |
| `hooks/manager.py` 的守卫决定 | 拒绝 `allow` 是对的（源码注释已说明） | 保持 |
| `git_checkpoint.py` 的 `_clean_commit` | 合法 JSON 但非对象时得到空结果（静默失败） | **保持并记录** |
| `queue/idempotency.py` 的 zadd | 缺 `member` 时写空成员（永久僵尸条目） | **加校验拦截** |
| `api/skills.py` 的网关密钥比较 | 普通 `!=`，有时序侧信道 | **加常数时间比较** |
| `api/desktop_infer.py` 的密钥比较 | 同上 | **加常数时间比较** |

### 10.6 这一段自己引入并修正的 bug

| 轮次 | bug | 教训 |
|---|---|---|
| 171 | `fmt.Sprint` 用于不可序列化值 → 栈溢出 | 不可序列化要用固定占位串 |
| 175/177 | 误判 `Get-Content` 的 CJK 乱码为文件损坏 | `Get-Content` 用系统码页读 UTF-8；**全仓扫描确认 0 损坏** |
| 178 | 手写 `itoa` | `strconv.Itoa` 就在标准库 |
| 179 | 手写 `sortStrings` + `itoaHook` | 同上 |
| 180/181 | 两个包的行数统计含了测试文件 | 见 §10.1 |
| 188 | 第三次手写 `sortStrings` | **建立硬规则** |
| 196 | `checkpointText(nil)` 返回 `"<nil>"` | `fmt.Sprint(nil)` 是安静陷阱 |
| 199 | 第四次手写 `isPositiveInfinity` | 同上规则（`math.IsInf`） |
| 201 | 又是手写 helper | 同上 |

**四次手写标准库已有功能**，是本段最反复的错误。

### 10.7 依旧不能迁移的部分

与 §5 / §9.7 结论一致，这一段新增确认：

- `queue/worker.py`(1 133)：消费循环，需真实 Redis Streams。
- `hooks/runner.py`(456)：Python 子进程 / 命令 / webhook 执行。
- `mcp/client.py` 传输层：stdio 子进程与 HTTPS+SSE。
- `api/*.py` 的 46 个 async 路由：Go 网关是原生实现。
- `isolation/win_launch.py`：仍卡在 `EXTENDED_STARTUPINFO_PRESENT`。

## 11. 第 203–216 轮的增量与纯逻辑迁移的完成

> 更新于 2026-12-10（第 216 轮）。这一段 14 轮全部有提交与 tag。

### 11.1 第 208 轮清单的 2 767 行全部完成

| 文件 | 行数 | 完成轮次 |
|---|---|---|
| `context/claude_md.py` | 154 | 209 |
| `context/branch_condense.py` | 159 | 210 |
| `shadow/lazy.py` | 52 | 211 |
| `shadow/read_through.py` | 60 | 211 |
| `shadow/apply.py` | 355 | 212 |
| `core/agent_skill_selector.py` | 391 | 213 |
| `core/capabilities.py` | 550 | 214 |
| `core/task_router.py` | 1 046 | 215 |

### 11.2 这一段新建了三个包

| 包 | 行数 | 文件 | 对应 Python |
|---|---|---|---|
| `internal/skill` | 5 767 | 11 | `skill/` 2 026 行 |
| `internal/context` | 2 124 | 5 | `context/` 685 行 |
| `internal/core` | 3 784 | 6 | `core/` 2 834 行 |

这三个包都是**整包新建**——它们在第 202 轮的清单里完全没有出现。

### 11.3 完成 §10.4 留下的 `skill/` 整包缺口

`skill/` 是第 202 轮用行数比值发现的第二个整包缺失（2 026 行）。
第 203–207 轮分五块完成：版本比较、frontmatter 解析、模板渲染、
存储路径安全、目录加载与名字派生。

### 11.4 这一段发现并修正的自己的 bug

| 轮次 | bug | 教训 |
|---|---|---|
| 206 | `checkpointText(nil)` 返回 `"<nil>"` | `fmt.Sprint(nil)` 是安静陷阱 |
| 206 | 手写 `isPositiveInfinity` | 第四次；`math.IsInf` 就在标准库 |
| 206 | 手写 `itoa`（注释里还自认是 `strconv.Itoa` 别名） | 第五次 |
| 206 | 手写 `maxInt` | 第六次；Go 1.21+ 有内置 `max` |
| 206 | `EvalSymlinks` 对不存在路径失败 → 符号链接逃逸未发现 | 与 `skill/store.go` 同一修法的第二份 |
| 211 | 同一个 `EvalSymlinks` 错误再犯 → 读穿透永远不生效 | 第二次；两条端到端测试同时失败 |
| 214 | `WorkstationType` 只写了四个值 | 同一个枚举在另一个文件多一个 |
| 214 | 差点重复实现 `DetectShadowConflicts` | 先对账再动手 |

**手写标准库已有功能达到六次**，是这一段最反复的错误。

### 11.5 这一段发现的源实现特征

全部用 Python 跑源实现确认，不靠读代码推断：

| 位置 | 特征 |
|---|---|
| `upgrade.py` 的 `version_key` | 后缀里的数字也进数字段 → `1.0.0-beta.1` 被判为比 `1.0.0` 更新 |
| `skillmd.py` 的版本归一 | `2.1.0` 保持字符串（对），但 `2.10` 会变浮点 2.1 → 丢版本信息 |
| `store.py` 的 `tenant_id=0` | `str(0) == "0"` 是真值 → 全局共享分支与 `scope=tenant` 校验**均不可达** |
| `store.py` 的 `market_origin` | URL 形式的 source 无法往返（`partition("/")` 只按第一个 / 切） |
| `apply.py` 的 `deleted` 分支 | 目标不存在时**不算冲突** |
| `capabilities.py` 的 `resolve_dependencies` | `visited` 初始不含根 → **根能力会作为自己的依赖出现** |
| `task_router.py` 的两个分词 | 阈值 **1 vs 2**（`capabilities` 用 1，`task_router` 用 2） |
| `task_router.py` 的环处理 | 排序**丢任务**，分层**保留** → 同一文件两种行为 |
| `task_router.py` 的 IP 正则 | `\b` 不阻止后面跟 `.` → `1.1.1.1.1` 截出前四段 |

这些都在测试里用**断言写死了错误结果**，防止将来被「顺手修好」
而两边分叉。

### 11.6 全仓实测规模（第 216 轮）

```
internal 非测试        191 767
internal 测试          126 969
cmd 非测试               3 088
────────────────────────────────
Go 生产代码            194 855
Go 合计                321 824

python-engine          102 469
────────────────────────────────
生产代码覆盖比            1.90×
```

**59 个包全绿，5 658 个用例，0 失败，`gofmt -l .` 为 0。**

### 11.7 纯逻辑迁移已到底：一个需要核实才能说的结论

第 207 轮我曾写过「到底了」，第 208 轮发现又漏了 8 个目录。

这一次的结论有不同的依据：**6 个比值 0.00 的目录全部核实到了文件级**。

| 目录 | 判定 | 核实方式 |
|---|---|---|
| `shadow/` 3 914 | 包布局差异 | **10 个文件逐一映射**到 `internal/isolation/*.go` |
| `shellsafe/` 952 | API 形状差异 | Go 用 `ShellProgramParser` 注入，内部函数被重构 |
| `middleware/` 389 | 按设计不迁 | `AuthMiddleware`/`RateLimitMiddleware` 在 Go 侧有同名实现 |
| `chaos/` 268 | **真缺口** | 故障注入需运行时钩子 |
| `trace/` 186 | 大部分已覆盖 | `TraceWriter` 在 `trace_stream.go` |
| `interfaces/` 148 | 按设计不迁 | Python Protocol；Go 用 interface 且在使用处定义 |

只有 `chaos/`(268) 是真缺口，而它需真实运行时。

剩下的纯逻辑候选只有 `core/prompt_library.py`（383 行）。

### 11.8 仍旧不能迁移的部分

与 §5 / §9.7 / §10.7 结论一致，这一段新增确认：

- `core/context_bus.py`(392)：Redis pubsub
- `context/manager.py`(367)：数据库
- `chaos/injector.py`(211)：运行时故障注入
- `skill/store.py` 的真实写入：需文件系统（已用 tempdir 验证路径安全）

## 12. 第 217–243 轮：从清理到切片，再到边界

这一段分三个阶段，每个阶段的结论都推翻了上一个阶段的假设。

### 12.1 清理（217–231）

从「字节级删减」开始：手写 `itoa`、重复的 `canonicalize`、
未使用的 `const`。第 219–222 轮建了三个新包（`textlimit`、
`pathresolve`、`device` 的整理）。

第 224 轮转向 `golangci-lint --enable=unused`，登记 79 个未用符号，
分三类处理：有能力但缺实例化→补接线函数；实现完整但调用方在
Python→注释而不删；写一半→记录决策点。最后剩 10 处，全部有
注释说明为何不删。

第 231 轮定位了真正原因：**双引擎并存**。`internal/api` 里
**引用** 173 次 / **方法调用** 75 行 / **`GetJSON` 调用点** 18 处（第 246 轮订正，见下）。P6 的剩余不是「缺代码」而是「未切换」：以前写的「227 处转发」是引用数，不是调用数。

### 12.2 切片（232–241）

先挑候选（数据源在哪 / 是否专用端点 / Go 有没有能力），
再逐个补缺口。技能列表那个切片补了四个缺口才动手。

六个切片加一次迁移，`GetJSON` 调用点从 25 降到 18：

| 轮次 | 端点 |
|---|---|
| 236 | 技能列表 |
| 237 | zcode 插件列表 |
| 238 | 插件命令列表 |
| 239 | 内置插件列表 |
| 240 | 出站能力判定 |
| 241 | 必需表诊断 |

难度递减：4 个缺口 → 1 个 → 0 个 → 0 个 → 0 个 → 修正一个误判。
**难度差别不在端点复杂度，在「Go 侧的对应实现迁到了哪一层」。**

### 12.3 边界（242–243）

把剩下 21 处的规模量了出来：约 **2 700 行**。

- `internal/deps/*`（5 处调用）背后是 `api/deps.py` **1 753 行** 的包管理子系统
- `browser-status` 背后是 `tools/browser.py` **826 行**的 Playwright 运行时探测
- `knowledge-runtime` 需要新写 HTTP 探测（`InterpretProbe` 只接受已有结果）

**切换路线到此为止。** 再往前是「按 Python 行为写一个 Go 实现」，
不是改调用点。

### 12.4 一件需要记住的事

这 27 轮里，「我以为知道了」而出错的次数比「不会写代码」多得多：

- 建测试前没对账现有测试（第 240 轮）
- 凭包名里没有关键词就断定没能力（第 241 轮）

**可信的方法只有一个：读源实现，跑对比，验证输出。**

完整结论见 `p6-conclusion.md`。

## 13. 第 244–255 轮：新迁移、三次口径错误、以及一个从未生效的检测

第 243 轮写完 P6 结论后，这 12 轮做了三件事：完成三个新迁移、
尝试清理遗留字段、核实剩余规模。

### 13.1 三个新迁移（244–250）

与切片不同：切片是「验证两个实现等价后改调用点」，新迁移是
「补上 Go 侧不存在的那一层」。

| 轮次 | 产出 | 缺的是什么 |
|---|---|---|
| 244 | `knowledge.ProbeEndpoint` | `InterpretProbe` 只接受已解析的探测结果，没有发 HTTP 的函数 |
| 248 | `RedisClient` 加 `ZRevRange` / `HGetAll` | 作业索引靠 sorted set，接口里没有 |
| 249–250 | `loadJobListFromRedis` + `Get`/`Kill` | 判定函数已存在，缺读 Redis 那一段 |

三个都是「能力已经存在，差一个接口或一段 IO」，不是「从零
写一个子系统」。这与 `deps`（1463 行从零）的性质完全不同。

数字：`GetJSON` 调用点 19 → 16，`PostJSON` 28 → 27。

### 13.2 一次清理尝试与两次统计错误（251）

想清理已切 handler 的 `pythonClient` 字段。两次统计都错：

1. 按**文件**计数 → 得到「15 个可清理」，第一个动手就编译失败（`PluginHandler`
   的方法分散在两个文件）
2. 按**类型**聚合 → 说「只剩 1 个」，核实又错（正则 `func \(\w+ \*Type\)[^{]*\{`
   被 `shadowCall` 签名里的 `map[string]interface{}` 干扰）

**实际只清理了 1 个**（`ZcodePluginsHandler`）。

### 13.3 剩余规模从 2700 修正到 1460（253）

逐行看了 `deps.py` 与 `browser.py`：

- `deps`：1463 行代码、9 个端点，**内容可移植**（子进程 + PyPI +
  文件），只是量大
- `browser-status`：只依赖 45 行，但 9 个字段里 1 个（`playwright_installed`）
  必须问引擎 → **不值得切**

**按文件行数估算是错的，按「端点实际调用的那部分」才是对的。**

### 13.4 一个从头到尾只产生过误报的检测（254）

会话里每次改完 CJK 文档都用「GBK 往返」检查乱码。最终验证时
报了 2 个旧文档，查了发现**两处都是假阳性**（`## 0. 摘要` 与一行
纯 ASCII 的 `grep` 命令）。

这是第 5 次同类误报。第二次尝试（找典型乱码字符）**更糟**——把
`重` / `装` / `删` 也列进了标记，而它们是「重要」「安装」「删除」。

可靠的只有两条：**UTF-8 严格解码不抛异常** + **无 `U+FFFD`**。

这个检测方法从头到尾**只产生过误报，没有产生过真阳性**。

### 13.5 三次同源错误

| 轮次 | 错法 | 报出 vs 真实 |
|---|---|---|
| 246 | 「引用」当「调用」 | 227 vs 75 |
| 251 | 「按文件」当「按类型」 | 15 vs 2 |
| 253 | 「按文件行数」当「按端点依赖」 | 2700 vs 1460 |

共同点：**用一个容易数、但对不上口径的量去估算**。前两次的数字
看起来自洽（每次切片减 1，单调递减），所以从没被质疑。

### 13.6 教训的归类

这 12 轮里出的错，**没有一个是「不会写代码」**。三类：

1. **统计口径**（3 次）—— 见 13.5
2. **纯函数的输入契约没读透**（3 次）—— `Descriptor()`（238）、
   `InterpretProbe()`（244）、`ResolveJobKill()`（250）
3. **删符号前没搜全引用**（1 次）—— 249 删 `net/url` 时 `Get`/`Kill` 还在用

第 3 类是第 4 次犯（229、230、249 三次实际破坏了编译）。

这三类都不需要更多知识，只需要一个动作：**写下数字/调用前，先把
它数一遍、把它读一遍、把它搜一遍。**

