# P6 结论

> 覆盖第 54–243 轮。P0–P5 已在更早的轮次完成，本文件给出 P6 的完整结论。

## 1. 一句话

Go 侧有 195 699 行生产代码、129 936 行测试、59 个包、5 786 个用例，全部
通过；但 `internal/api` 里仍有 **16 处 `GetJSON` + 27 处 `PostJSON`
调用点**转发给 Python 引擎。P6 的目标不是
「把 Python 删掉」，而是**逐点验证 Go 侧实现与 Python 等价，然后切换**。

## 2. 六个阶段的完成状态

| 阶段 | 内容 | 状态 |
|---|---|---|
| P0 | 骨架（目录、构建、CI） | 完成 |
| P1 | 壳层（Wails v3.1.0 替换 Electron） | 完成 |
| P2 | 桥（IPC → 进程内调用） | 完成 |
| P3 | 网关（Python 网关合并进 Go 进程内） | 完成 |
| P4 | 移除（Electron、旧 IPC 资产） | 完成 |
| P5 | 清理（文档、Python 测试、注释） | 完成 |
| P6 | **Python → Go 迁移** | **进行中：切换部分完成，新迁移未开始** |

P6 的两个子阶段：

- **P6-A 切换**：Go 侧已有等价实现，改调用点。**完成 9 个端点，`GetJSON` 调用点 25 → 16、
  `PostJSON` 28 → 27。**
- **P6-B 新迁移**：Go 侧没有实现，要按 Python 行为写。**未开始，约 1 460 行。**

## 3. 九个端点

| 轮次 | 端点 | 难度 | 原因 |
|---|---|---|---|
| 236 | 技能列表 | 补 4 个缺口 | Python 有分层的根解析，Go 只迁了一半 |
| 237 | zcode 插件列表 | 补 1 个缺口 | 能力已齐，只缺默认目录 |
| 238 | 插件命令列表 | 零缺口 | 能力与默认目录都已就位 |
| 239 | 内置插件列表 | 零缺口（但结构不同） | 字段能对上，`AvailableBuiltinPlugin` 是算出来的 |
| 240 | 出站能力判定 | 零缺口 | 逐行对应，还抓到一个文案错字 |
| 241 | 必需表诊断 | 修正一个误判 | 原以为 C 级，实际 `db.CheckMissingTables` 已存在 |
| 245 | 知识库运行时 | 需新写 HTTP 探测 | `InterpretProbe` 只接受已有探测结果 |
| 249 | 作业列表 | 接口没开 | `db.RedisClient` 缺 `ZRevRange` / `HGetAll` |
| 250 | 作业详情 / 取消 | 零缺口 | `joblifecycle.go` 三个判定函数已存在 |

**难度差别不在端点复杂度，在「Go 侧的对应实现迁到了哪一层」。**

前六个是「切换」（验证两个实现等价后改调用点），后三个是「新迁移」
（补上 Go 侧不存在的那一层）：245 写了 HTTP 探测、248 扩展了 Redis 接口、
249 写了读取函数。250 发现判定函数已存在。

## 4. 验证方式

每轮固定跑：

```
go build ./...                                    0 失败
go vet ./...                                      0 问题
go test ./internal/... ./cmd/... -count=1         5 786 用例 0 失败
gofmt -l .                                        0 未格式化
golangci-lint --enable=unused                     10 处（全部有注释说明）
```

跨语言对比用过三种：

1. **逐字段 JSON 对比**（237/239/241）：两边各自输出，比字段集合与值
2. **解析器对比**（238）：5 个构造输入，比 `Descriptor()` 输出
3. **端到端真实数据**（236）：跑真实仓库，得到 9 层搜索、15 个技能

**零值一致不算验证**。238 轮命令列表两边都是 0 个命令，那是「空集一致」，
证明不了解析逻辑——所以补了解析器对比。

## 5. 剩余工作的性质

18 处 `GetJSON` 里剩下的 11 处：

| 类别 | 数量 | 性质 |
|---|---|---|
| C 级（Go 无实现） | 12 处 | 约 1 460 行新迁移 |
| 不可切 | 5 处 | 工具定义由 Python 注入 / 通用代理 |

规模：

| 端点 | Python 实现 | 代码行数 | 结论 |
|---|---|---|---|
| `/internal/deps/*`（9 个端点） | `api/deps.py` | **1 463** | 可移植，量大 |
| `/v1/system/browser-status` | `tools/browser.py` | 45 | **不值得**（9 字段里 1 个要问引擎） |
| ~~`/v1/internal/knowledge-runtime`~~ | ~~`internal_knowledge.py`~~ | ~~76~~ | **已切完**（245 轮） |
| ~~`/internal/jobs`~~ | ~~`api/jobs.py`~~ | ~~49~~ | **已切完**（249/250 轮） |
| `/info` | 引擎进程信息 | 小 | 不可切 |

**约 1 460 行**。

第 242 轮写的「约 2 700 行」把 `browser.py` 的 826 行全算进去了，但那个
端点实际只依赖其中 45 行，且那 45 行里有 1 个字段 Go 侧拿不到。

**按文件行数估算是错的，按「端点实际调用的那部分」才是对的。**

**这就是为什么按行数估算 P6 剩余工作量一直不准**：代码行数衡量「写了多少」，
缺口衡量「接上了多少」，而接不上的那部分其实还需要「再写多少」。

## 6. 方法论沉淀

这一节是 190 轮里真正可复用的部分。每条后面是它被违反的次数。

### 6.1 删除与改写

**用行号 + `assert` 锚点，不用文本/正则匹配。**（违反 4 次）

三次失败：
- 中文注释的措辞与脚本里的不一致
- 正则要求文件结尾 `}\n\n`，但实际只有一个换行
- `const (` 括号匹配失效（`const (...)` 里没有 `{`，深度一直是 0，删穿了 33 行，
  带走了在用的 `processQueryLimitedInformation`）
- 正则 `^func (\([^)]*\) )?qqSendURL\(` 同时匹配方法和包级函数，删错了那个

**改写 CJK 文件必须验证替换计数。** 静默 MISS 会照常打印成功。

**`Get-Content` / `Set-Content` 会破坏 CJK。** 用 Python
`io.open(..., encoding="utf-8", newline="\n")`。行数统计同理——PowerShell 对
`p6-progress.md` 报 539 行，实际 719 行。

**中文文案的差异定位要导码点。** 控制台显示不可靠。240 轮定位「不置管」vs
「不管」，前两次按整行替换、读 `repr` 都失败，第三次导出
`U+7F6E`（置）才看清。

**GBK 往返检测有假阳性。** 单个汉字的 GBK 编码可能恰好是合法 UTF-8
（`前` → `ǰ`、`同` → `ͬ`）。短行（< 6 字符）和表格单元格里的单字会被误判。
会话里遇到 三次。

### 6.2 核实现有能力

**有包不等于有能力。** 这个错误在会话里重复出现。要看它实现的是「数据」还是「策略」。
要看它实现的是「数据」还是「策略」。

**名字相似不等于同一个东西。**（5 次）
- `WorkstationType` vs `TargetWorkstation`
- `ModeAsk` 是 checkpoint 索引，不是提问模式
- `.skill.json` 两种含义（`SkillSidecarSuffix` vs `SkillMetaFileName`，差一个点）
- `EnabledSkillRoots` 需要参数，不是「返回全部」
- `BrowserViewStatus`（Wails WebView）vs `browser_runtime_status()`（Playwright）

**不要凭「包名里没有关键词」断定没有能力。**（第 241 轮，误判
`diagnostics/tables` 为 C 级）
`db.CheckMissingTables` 的名字里既没有 `diagnostics` 也没有 `tables`，但它是
那个端点真正的实现。**正确做法：读 Python 侧的实现看它查什么数据，再去 Go
侧找那个数据源。**

**建测试前先对账现有测试。**（违反 4 次）
第 240 轮写 `TestBuildEgressCapabilityCooperative` 撞上 `status_test.go` 里的
同名测试，编译失败。

### 6.3 写代码

**写 `sort` / `itoa` / `max` / `min` / `IsInf` / `IsNaN` 助手前先搜 stdlib。**
（违反 9 次）
第 218 轮移除 3 个手写 `itoa`，其中 `isolation/shadowworktree.go` 那个是
O(n²)（`append([]byte{c}, digits...)`）。

**`golangci-lint --enable=unused` 要加 `--max-issues-per-linter=0
--max-same-issues=0`**（默认上限 50）。盲区：**不报告库包里导出但无人调用的
符号**（例如 `plugins.EnabledZcodeSkillRoots`）。

**跨语言对比要看端点实际输出，不是结构体字段。**
`nil` 切片序列化成 `null`，Python 是 `[]`。第 238 轮第一版对比直接读
`cmd.Skills` 字段，得到两处「差异」；改走 `Descriptor()` 后归零。

**`go run ./tmp/xxx` 的工作目录是仓库根**，不是包目录。第 233 轮写
`filepath.Join("..", "..", "tmp", ...)` 导致 Go 返回 0 个技能，差点误判为实现
bug。

**测试期望写错时，先怀疑期望。** 第 235 轮期望 4 层搜索，实际 5 层——原因是
`tenantID=0` 经 `fmt.Sprint` 得到 `"0"`（非空），走「有身份」分支，包含
tenant 层；`tenantSegment == ""` 那个「全局共享」分支**其实不可达**。

### 6.4 判断可行性

**切片三步判断**：
1. 数据源在哪（fs / Postgres / Redis 可切；Python 进程内状态不可切）
2. 是不是专用端点（通用代理没有单点可切）
3. Go 有没有能力（**但要按 6.2 的方式核实**）

**先跑对比，再决定。** 第 233 轮验证「数据源相同」不够——**同目录、不同枚举
规则是可能的**（单文件技能 vs `SKILL.md` 目录）。

### 6.5 统计量必须对得上口径

这一条单独列，因为它在会话里犯了三次，每次的错法都不同，但根因相同。

| 轮次 | 报出的数 | 真实数 | 错法 |
|---|---|---|---|
| 246 | `pythonClient` 调用 227 → 221 | 引用 173、方法调用 75 | 把「字样引用数」当「调用数」 |
| 251 | 15 个 handler 零调用可清理 | 1 个 | 按**文件**数，漏掉跨文件的同类方法 |
| 253 | 剩余约 2 700 行 | 约 1 460 行 | 按**文件行数**数，没看端点实际依赖哪部分 |

三次都是「用一个容易数、但对不上口径的量去估算」。而且前两次的错误数字
**看起来自洽**——每次切片减 1，得到 226、225、224……一个单调递减的数列，
所以从来没被质疑。

**可用的做法**：

1. **先定义口径再数**。说「调用」就只数调用点，说「引用」就说明含不含注释
   与字段声明。
2. **数字要能被别人复核**。227 在 11 个文档位置出现过，但没有任何一处说明它
   怎么数出来的——这种数字不该写进进度报告。
3. **优先用工具而不是正则**。`golangci-lint --enable=unused` 比手写扫描可靠；
   `go/ast` 比「花括号配对」可靠（第 251 轮的正则被 `map[string]interface{}`
   里的花括号击败）。
4. **估算规模时按「实际依赖」而不是「文件大小」**。`browser.py` 826 行，但
   那个端点只用 45 行——差 18 倍。

### 6.6 纯函数的输入契约要读透再用

第 250 轮切 `jobs` 的 Kill 时，我先调 `ResolveJobKill(snapshot)` 判断「该不该
写标志」，然后写标志，再调一次。第一次就报错：

```
kill failed: could not publish the kill flag
```

因为 `ResolveJobKill` 是**纯判定函数**，它的第 5 道检查正是
`KillFlagWritten`——它期望调用方**已经写好标志**。

正确做法是判两次：投影判定（把 `KillFlagWritten` 假装成 true，只问前四道）
→ 写标志 → 最终判定。

类似的情形在会话里出现三次：

| 轮次 | 函数 | 误解 |
|---|---|---|
| 238 | `Descriptor()` | 以为结构体字段什么样、JSON 就什么样（`nil` 切片 vs `[]`） |
| 244 | `InterpretProbe()` | 以为它接受 URL，实际接受**已解析**的探测结果 |
| 250 | `ResolveJobKill()` | 以为它只判定前四道，实际第 5 道也判 |

**共同点：函数的注释写了它「做什么」，但我按「我想让它做什么」去用了。**

读一个纯函数时，除了看它做什么，还要看**它假设调用方已经做了什么**。后者
通常写在注释里（「对应 xx 的判定逻辑」「只在 … 之后调用」），但容易被跳过。


## 7. 交接

**如果继续 P6**：

只剩 **`deps`** 一项（1 463 行代码、9 个端点）。

1. 先读 `internal/api/deps_admin.go`（503 行）看 9 个路由各自要什么
2. 然后按「九个端点」拆分，每个都对应 Python 一个函数：
   `list` → `parse_pip_list` / `search` → `_lookup_pypi` / `install` →
   `_run_tool` / `snapshots` → 文件读写
3. 子进程那部分用 `os/exec`，注意 `_drain` 的并发收集（stdout/stderr
   同时读）
4. **引擎不在的时候也应该能列包**——`pip list` 不需要引擎，只需要
   Python 环境。这是切换带来的实际收益。

**不值得切的**：`/v1/system/browser-status`。它只调
`browser_runtime_status()`（45 行），9 个字段里 8 个能从环境变量
算，但 `playwright_installed` 必须问引擎——切了还是要调。
`tools/browser.py` 其余 700+ 行是 Playwright 的浏览器管理，那不是
这个端点的依赖。

**如果只做维护**：`internal/api` 的 16 处 `GetJSON` + 27 处 `PostJSON`
是稳定的，Python 引擎仍在正常工作。切了 9 个端点意味着这 9
个端点不再依赖 Python 进程——那是可用性的实际提升，不是重构洁癖。

**已知未验证的部分**（诚实清单）：

- `isolation` 的 `LaunchRestricted` / `RestrictedSession` /
  `LaunchAppContainer` 没有端到端验证（`EXTENDED_STARTUPINFO_PRESENT` 返回
  `ERROR_INVALID_PARAMETER(87)`）
- 第 241 轮 `checkTables` 的成功分支没验证（本机无 Postgres）
- `market.RemoteFetcher.verify` 的安全缺口未修（`fetchAndParse` 只检查
  `Signature != nil`，伪造一个 `signature` 字段就能消掉 `unsigned_items` 警告）
- `gateway.Orchestrator` 零构造点，`OnUsage` / `OnError` / `OnSpanStart` /
  `OnSpanEnd` 从未设置
- `-race` 不可用（`CGO_ENABLED=0`）
- **`pythonClient` 字段的清理 backlog 没有可靠的数字**。
  第 251 轮两次统计都错（按文件计数漏掉跨文件方法；按
  类型聚合时正则被签名里的 `interface{}` 干扰）。只能人工
  逐文件核实。
- **作业列表的进程内回退行为不等价**。Python 在 Redis 不可用时
  退到它自己的 `_jobs` 字典，Go 侧没有那张表，所以报 503 而不是
  返回空列表。**方向是对的，但它确实是行为差异。**

## 8. 数字

```
Go 生产      195 699
Go 测试      129 936
Go 合计      325 635
Python       102 469
internal 包       59
测试用例       5 786
未用符号          10
GetJSON 调用点      16
PostJSON 调用点     27
```

