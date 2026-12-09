# P6 剩余未覆盖清单

> 第 208 轮重新对账。方法：**自动发现**全部 Python 目录（不手写清单），
> 对每个目录算「Go 非测试行数 / Python 行数」，再对 0.00 的目录**逐个核实**。

## 上一轮的结论是错的

第 202 轮我写了「唯一剩下的整包缺口是 `skill/`，完成之后 P6 的纯逻辑
迁移就到底了」。

第 207 轮完成 `skill/` 之后，本轮做收尾对账，**发现还有 8 个目录的比值
是 0.00**。

根因还是同一个：**手写清单**。第 202 轮我列了 22 个目录，而
`python-engine/app/` 下实际有 **30 个**。漏掉的 8 个从未进入视野。

这条教训现在要升级成规则：**对账必须是自动发现的，不能有手写清单**。

## 一、8 个 0.00 目录的真实情况

逐个核实的结论——三类，只有第一类是真缺口：

### 1.1 真缺口：纯逻辑未迁（约 2 767 行）

| 文件 | 行数 | 内容 | 依赖 |
|---|---|---|---|
| `core/task_router.py` | 1 046 | 任务路由：优先级、子任务拆分、用量累计 | 零（决策层） |
| `core/capabilities.py` | 550 | 能力注册表：参数校验、结果归一、预载 | 零（定义层） |
| `core/agent_skill_selector.py` | 391 | 角色画像与技能匹配 | 零 |
| `shadow/apply.py` | 355 | 影子变更应用：模式判定、原子写、还原 | 零件（tempdir 可测） |
| `shadow/read_through.py` | 60 | 读穿透：根解析与列表 | 零 |
| `shadow/lazy.py` | 52 | 惰性影子：回退与拒绝话术 | 零 |
| `context/branch_condense.py` | 159 | 分支压缩：头尾切分、抽取式摘要 | 零 |
| `context/claude_md.py` | 154 | 指令链组装与截断 | 零（文件系统） |
| **合计** | **2 767** | | |

`shadow/` 的三个文件是第 178–182 轮迁移 `shadow/*` 时的遗漏——那几轮做了
`gitguard` / `manifest` / `paths` / `clone` / `worktree` / `manage`，
但 `apply` / `lazy` / `read_through` 没进队列。

### 1.2 按设计不迁（不计入缺口）

| 目录 | 行数 | 理由 |
|---|---|---|
| `middleware/` | 389 | FastAPI 中间件。Go 网关用原生 `http.Handler` 链，形状不同 |
| `interfaces/` | 148 | Python Protocol（`CacheClient` / `LLMProvider` / `VectorStore`）。Go 用 interface 且在**使用处**定义，不需要对应的声明文件 |
| `core/container.py` | 63 | DI 容器。Go 用构造函数注入 |

`middleware/auth.py` 的 `AuthMiddleware` 在 Go 侧**有同名实现**（4 处命中），
所以它其实已迁——只是包的位置不是 `internal/middleware`。

### 1.3 需真实外部系统（不计入缺口）

| 文件 | 行数 | 依赖 |
|---|---|---|
| `core/context_bus.py` | 392 | Redis pubsub |
| `context/manager.py` | 367 | 数据库（上下文持久化） |
| `chaos/injector.py` | 211 | 故障注入的运行时钩子 |

`chaos/` 是混沌工程工具，只在测试环境跑。它的 `unsupported_reason` 在
Go 侧有同名命中，说明至少一部分已迁。

## 二、已确认完成的目录（比值 ≥ 1.0）

| 包 | Python | Go（非测试） | 比值 |
|---|---|---|---|
| `api` | 9 666 | 56 687 | 5.86 |
| `isolation` | 4 969 | 9 352 | 1.88 |
| `backends` | 1 348 | 2 345 | 1.74 |
| `plugins` | 2 341 | 3 726 | 1.59 |
| `providers` | 2 104 | 3 269 | 1.55 |
| `gateway` | 3 703 | 5 694 | 1.54 |
| `knowledge` | 1 982 | 2 881 | 1.45 |
| `skill` | 2 026 | 2 723 | **1.34**（第 207 轮完成） |
| `observability` | 569 | 610 | 1.07 |
| `tools` | 14 657 | 14 908 | 1.02 |
| `subagent` | 5 012 | 5 070 | 1.01 |

注：`isolation` 的 9 352 行**包含** `shadow/*` 的全部迁移（`gitguard` /
`manifest` / `paths` / `clone` / `worktree` / `manage` / `quota` /
`reconcile` / `migrate`）。所以 `shadow/` 目录的 0.00 是**包布局差异**，
不是缺口——但 §1.1 列的三个文件确实没迁。

## 三、比值 < 1.0 但差距来自外部依赖

| 包 | Python | Go（非测试） | 比值 | 差距来源 |
|---|---|---|---|---|
| `media` | 1 086 | 197 | 0.18 | 媒体处理需 ffmpeg 子进程 |
| `commands` | 318 | 138 | 0.43 | 命令注册表，需插件装载 |
| `queue` | 3 629 | 1 705 | 0.47 | 消费循环需 Redis Streams |
| `mcp` | 2 077 | 1 331 | 0.64 | 传输层需子进程 / HTTPS |
| `memory` | 5 831 | 4 218 | 0.72 | 服务层需 PostgreSQL |
| `agent` | 24 017 | 19 627 | 0.82 | 运行时装配需 LLM + DB |
| `hooks` | 1 531 | 1 270 | 0.83 | 执行器需子进程 |
| `pricing` | 465 | 390 | 0.84 | 价格表需远端更新 |

## 四、`core/` 与 `context/` 是下一个主战场

`core/`（2 834 行）与 `context/`（685 行）合计 3 519 行，其中可做的纯逻辑
约 2 300 行。这两个目录第 202 轮的清单里**完全没有**。

建议顺序（纯逻辑优先，行数小的先建立信心）：

1. `context/claude_md.py`（154）— 指令链组装与 UTF-8 截断
2. `context/branch_condense.py`（159）— 头尾切分与抽取式摘要
3. `shadow/lazy.py`（52）+ `shadow/read_through.py`（60）— 小但补齐 `shadow`
4. `shadow/apply.py`（355）— 原子写与还原（tempdir 可测）
5. `core/agent_skill_selector.py`（391）— 角色画像与匹配
6. `core/capabilities.py`（550）— 能力注册表
7. `core/task_router.py`（1 046）— 最大的一块，最后做

## 五、方法上的三条硬规则

第 141、187、202、208 轮都因对账方法本身出问题而浪费过工作量。规则：

1. **自动发现目录，不手写清单**。第 202 轮手写 22 个，实际 30 个。
2. **用文件级行数比值，不用符号名匹配**。整包缺失时符号名扫描查不出
   任何东西——Python 的函数名在 Go 侧根本不存在，扫描输出与「部分迁移」
   无法区分。
3. **比值 0.00 必须逐个核实**。`shadow/` 的 0.00 是包布局差异（逻辑在
   `internal/isolation`），`interfaces/` 的 0.00 是按设计不迁。直接把它
   们当成缺口会白做一遍。

## 六、当前总账

```
Python 总行数              102 469
Go 生产代码（非测试）      195 000+（skill 包加入后）
Go 测试代码               ~100 000
────────────────────────────────────
57 个包全绿，5 435 个用例，gofmt 0

剩余可真做纯逻辑           2 767 行
按设计不迁                   600 行
需真实外部系统             2 500+ 行（含各包装配层）
```
