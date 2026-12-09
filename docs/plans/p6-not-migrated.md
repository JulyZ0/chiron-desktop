# 不迁移清单与理由

> 更新于 2026-12-09（第 48 轮），**第 202 轮复核**。这里记录**主动决定不迁**
> 的部分与理由，与「还没做」区分开——前者是结论，后者是待办。
>
> 第 202 轮复核结论：本清单的全部条目仍然成立，没有一条因为后续迁移而
> 失去理由。另需明确一点——**`skill/`（2 026 行）不属于本清单**，它是
> 「还没做」而不是「决定不迁」，见 `p6-remaining.md`。

## 判断标准

一项代码进入这个清单，必须满足至少一条：

1. **目标平台用不到**：Windows 桌面应用里没有调用方
2. **语言惯性**：它是 Python 的语言特性产物，Go 里有等价物而不需要对应的代码
3. **没有调用方**：迁过去也没有代码会用它
4. **重复实现**：Go 侧已有的机制覆盖了同样的职责

反过来，只要存在实际调用场景，就不该进这个清单——那是「还没做」。

---

## 1. `kiri.py` + `container.py`（571 行）

**理由：目标平台用不到。**

这两个文件是 **Linux / macOS 的容器沙箱驱动**：

- `kiri.py`：探测本机的 Kiri 容器运行时（下载地址是 `.deb` / `.rpm` / `.dmg`，
  版本 0.2.2），检查 Docker socket，提供 `probe()` / `prepare()` / `install_hint()`
- `container.py`：基于 Kiri 的容器执行

**证据**：

```
_ASSETS = {
    ("linux", "amd64", "deb"): ...
    ("linux", "arm64", "rpm"): ...
    ("darwin", "arm64", "dmg"): ...
}
```

没有任何 Windows 条目。`_platform_key()` 也只返回这三种组合。

而 `chiron-desktop` 是 **Windows 桌面应用**：它的沙箱走的是 Job Object /
受限令牌 / AppContainer（`internal/isolation` 已实现 7 000+ 行）。

**如果要支持 Linux/macOS 版**，这两个文件需要迁——那时它们会从「用不到」
变成「必须做」。但那是另一件事，不该混在当前的 P6 里。

**Go 侧的对应关系**：`levelExecutable(LevelContainer)` 恒返回 false，
注释写明「kiri 未迁移：Windows 上本来就不支持」。

---

## 2. `interfaces/`（113 行，4 文件）

**理由：语言惯性 + 没有调用方。**

`cache.py` / `llm.py` / `vectorstore.py` 各定义一个 `Protocol`：

```python
class CacheClient(Protocol):
    async def get(self, key: str) -> str | None: ...
    async def set(self, key: str, value: str, ttl: int) -> None: ...
```

这是 Python 的**结构化类型**机制——用来给鸭子类型加类型检查。

Go 里 interface 本身就是结构化类型，不需要「为 interface 定义接口」。
而为不存在的实现写接口是**过早抽象**：真正的实现出现时，接口形状几乎总是
和预想的不同。

**Go 侧的做法**：`internal/gateway` 里需要什么就定义什么
（`LuaEvaler`、`CacheRedis`、`KeyResolver`），每个都是为了具体的调用点存在。

---

## 3. 平台层工具函数

**理由：没有调用方。**

| 文件 | 行数 | 为什么不需要 |
|---|---|---|
| ~~`redis_keys.py`~~ | 4 | **已迁**（第 53 轮）：`line_ledger` 会调用它，所以它有真实调用方。详见下方修正 |
| `envmode.py` | 14 | 判断是否生产环境。Go 侧由 `cmd/chiron-desktop` 的启动参数决定 |
| `audit_log.py` | 4 | 一个时间戳函数。Go 用 `time.Now().UTC().Format(...)` |
| `paths.py` | 83 | 各种路径解析。Go 侧已有 `internal/shell/secure/datadir` |

这四个是 Python 进程内的工具函数。它们只有被业务代码调用才有意义——
而那些业务代码要么已经迁完（路径、key 前缀），要么还在 SCC 里。

迁它们等于给没人调用的函数写 Go 版本，然后放置到有人需要的那天。

---

### 修正：`redis_keys.py` 从本清单移除

原先记的是「一个 key 前缀函数，Go 侧用函数类型在包内」。第 53 轮做
`subagent/line_ledger.py` 时发现它会调用 `rkey`——那个函数**有真实调用方**，
不满足本清单的标准 3（没有调用方）。

已迁为 `subagent.RKey(prefix, name)`。

这条修正说明清单需要随迁移进度复核：今天没有调用方的代码，明天可能就有了。

## 4. `elevated_helper.py` 的 CLI 入口与 `_low_il_launcher.py` 的进程包装

**理由：语言惯性。**

- `elevated_helper.main()`：`argparse` 解析 + `sys.stdout.reconfigure(encoding="utf-8")`
- `_low_il_launcher.main()`：读 `sys.argv`、`subprocess.call`、映射退出码

Go 里这些是 `cmd/` 下的 `main` 与 `flag` 包的事，不需要单独的模块。
**其中的逻辑部分已经迁了**：

- `PlanLauncher` / `SplitLauncherArgv` / `ParseLevelArg`：参数解析
- `LaunchPlanExitCode`：退出码映射（127 / 126）
- `StatusJSON` / `StatusSummary` / `RevokeJSON`：CLI 输出
- `HelperServer.Serve` / `Stop`：服务端生命周期

留下的是「怎么把命令行接上去」，那是 `cmd/` 的工作。

---

## 5. `__pycache__` 与测试文件

已在 P0 阶段清理或归档到
`D:\desket\gh\clone\_chiron-refactor-archive\`。

---

## 附：SCC-5 不在本清单里

`{agent, knowledge, memory, subagent, tools}` 五个包**不属于「不迁」**，
它们是「还没做」——存在真实调用场景，只是依赖关系太复杂（互为顶层 import，
没有拓扑序）。见 `p6-progress.md` §5.1。

把「还没做」写成「不迁」是自我欺骗。这份清单只收真正有结论的。
