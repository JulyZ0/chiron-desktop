# P6 剩余未覆盖清单

> 第 216 轮收尾对账。方法：**自动发现**全部 Python 目录，算「Go 非测试行数 /
> Python 行数」，再对 0.00 的目录**逐个核实到文件级映射**。

## 结论：纯逻辑迁移已到底

第 208 轮清单的 **2 767 行全部完成**（第 209–215 轮）。

剩下 6 个比值 0.00 的目录，**逐个核实后只有 1 个是真缺口**。

## 一、6 个 0.00 目录的逐项核实

| 目录 | Python | 判定 | 依据 |
|---|---|---|---|
| `shadow/` | 3 914 | **包布局差异** | 10 个文件全部映射到 `internal/isolation/*.go` |
| `shellsafe/` | 952 | **API 形状差异** | `inlinecode.go` 用 `ShellProgramParser` 注入，内部函数被重构 |
| `middleware/` | 389 | **按设计不迁** | FastAPI 中间件；`AuthMiddleware`/`RateLimitMiddleware` 在 Go 侧有同名实现 |
| `chaos/` | 268 | **真缺口** | 故障注入需运行时钩子 |
| `trace/` | 186 | **大部分已覆盖** | `TraceWriter` 在 `trace_stream.go` |
| `interfaces/` | 148 | **按设计不迁** | Python Protocol；Go 用 interface 且在使用处定义 |

### 1.1 `shadow/` 的文件级映射（3 914 行）

| Python | 行数 | Go |
|---|---|---|
| `manager.py` | 1 619 | `isolation/shadowmanage.go` |
| `worktree.py` | 779 | `isolation/shadowworktree.go` |
| `manifest.py` | 410 | `isolation/shadowmanifest.go` |
| `apply.py` | 355 | `isolation/shadowapply.go` |
| `clone.py` | 234 | `isolation/shadowclone.go` |
| `git_guard.py` | 196 | `isolation/gitguard.go` |
| `paths.py` | 131 | `isolation/shadowpaths.go` |
| `read_through.py` | 60 | `isolation/shadowlazy.go` |
| `checkpoints.py` | 58 | `manager.py` 的影子快照部分（已含在 `shadowmanage.go`） |
| `lazy.py` | 52 | `isolation/shadowlazy.go` |

**10 / 10 全部有对应。** 这是「Go 按依赖结构分包而不是按 Python 目录」
造成的必然结果——`shadow/*` 的逻辑在 `internal/isolation` 里。

### 1.2 `shellsafe/` 的形状差异（952 行）

Python 侧是 14 个内部函数（`executable_base`、`_flatten_command_string`、
`_find_exec_end`…）自己实现 shell 命令解析。

Go 侧把解析外包给了 `ShellProgramParser` 接口：

```go
func AnalyseInlineCode(command, dialect string, parser ShellProgramParser, ...)
func CommandCarriesInlineCode(command, dialect string, parser ShellProgramParser, ...)
func InlineCodeBodies(command, dialect string, parser ShellProgramParser, ...)
```

所以 `executable_base` 那类函数在 Go 侧**不存在对应符号**，但职责被覆盖了。
这是重构，不是缺口。

### 1.3 `chaos/` 是唯一真缺口（268 行）

`injector.py` 的 7 个函数（`pick_fault`、`load_active_faults`、
`unsupported_reason`…）全部未迁。

但它是**混沌工程工具**，只在测试环境注入故障。它的断言依赖真实运行时
（中间件链、Redis 会话、数据库事务），脱离运行时无法验证。

判定：**需真实外部系统**，不计入纯逻辑缺口。

## 二、全部 27 个 >100 行目录的比值

| 包 | Python | Go（非测试） | 比值 | 判定 |
|---|---|---|---|---|
| `media` | 1 086 | 197 | 0.18 | 需 ffmpeg 子进程 |
| `commands` | 318 | 138 | 0.43 | 需插件装载 |
| `queue` | 3 629 | 1 705 | 0.47 | 需 Redis Streams |
| `core` | 2 834 | 1 709 | 0.60 | **本轮完成**；余下需 Redis/DB |
| `mcp` | 2 077 | 1 331 | 0.64 | 需子进程 / HTTPS |
| `memory` | 5 831 | 4 218 | 0.72 | 需 PostgreSQL |
| `agent` | 24 017 | 19 627 | 0.82 | 需 LLM + DB |
| `hooks` | 1 531 | 1 270 | 0.83 | 需子进程 |
| `pricing` | 465 | 390 | 0.84 | 需远端价格表 |
| `subagent` | 5 012 | 5 070 | 1.01 | ✅ |
| `tools` | 14 657 | 14 908 | 1.02 | ✅ |
| `observability` | 569 | 610 | 1.07 | ✅ |
| `context` | 685 | 837 | 1.22 | ✅（`manager.py` 需 DB） |
| `skill` | 2 026 | 2 723 | 1.34 | ✅ |
| `knowledge` | 1 982 | 2 881 | 1.45 | ✅ |
| `gateway` | 3 703 | 5 694 | 1.54 | ✅ |
| `providers` | 2 104 | 3 269 | 1.55 | ✅ |
| `plugins` | 2 341 | 3 726 | 1.59 | ✅ |
| `backends` | 1 348 | 2 345 | 1.74 | ✅ |
| `isolation` | 4 969 | 10 130 | **2.04** | ✅（含全部 `shadow/*`） |
| `api` | 9 666 | 56 687 | 5.86 | ✅ Go 网关为原生实现 |

`llm/`（65 行）小于阈值，不列表。

## 三、`core/` 剩余的 1 125 行

| 文件 | 行数 | 判定 |
|---|---|---|
| `context_bus.py` | 392 | 需 Redis pubsub |
| `prompt_library.py` | 383 | **可做**（模板库定义） |
| `container.py` | 63 | 按设计不迁（DI 容器） |
| 其余 | ~287 | 需 LLM / DB |

`prompt_library.py` 是下一批的唯一纯逻辑候选。

## 四、当前总账（第 216 轮）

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

## 五、自动发现的方法修正

第 202 轮我写「22 个目录」，实际有 **28 个**。
第 208 轮我写「30 个」，实际也是 **28 个**——那次多数了两个。

两次都是**手写清单**。规则现在是：

1. **自动发现目录**，不手写
2. **文件级行数比值**，不用符号名匹配
3. **比值 0.00 必须核实到文件级映射**——本轮 6 个里只有 1 个是真缺口，
   其余是包布局差异、API 形状差异、或按设计不迁

第 3 条是本轮新增的强化：前两轮我只做到「发现 0.00」，没做到「逐个
核到文件」。这轮把 `shadow/` 的 10 个文件逐一映射后，才敢断言「已覆盖」。

## 六、剩下的都是什么

```
剩余纯逻辑候选           383 行（prompt_library.py）
按设计不迁               600 行
需真实外部系统          ~4 800 行（各包装配层 + chaos）
```

**P6 的纯逻辑迁移已到底。** 再往下只有 `prompt_library.py` 一项，
之后所有剩余代码都需要真实 Redis / PostgreSQL / 子进程 / git 仓库 /
MCP 服务端才能验证。继续迁移只会增加不可靠的面积，不会增加可信度。

## 七、第 231 轮的重要修正

本文档上面把大量模块归为「等组装层」，并说组装层尚未迁移。

**那个判断是错的。** `cmd/chiron/main.go`（530 行）的组装
相当完整：Postgres 主从、Redis、审计消费者、广播、存储、会话、
路由全在；`cmd/` 下已有五个可执行程序。

真实状态是**双引擎并存**：`internal/api` 里有 **30 个文件、173 次 `pythonClient` 引用
（含注释）、`GetJSON` 调用点 18 处**
调用 `pythonClient` 转发给 Python 引擎，而 Go 侧已经实现了对应的第二份。

**所以 P6 剩余工作不是「缺代码」，是「没切换」。**

详见 `docs/plans/p6-wiring.md`。
