# #9 进程外扩展运行时：清单契约盘点与设计

> 状态：**P0 已实施**（`9e02098`），**P1 已实施**，P2 仍是设计。下文「一、三种清单」记录的是实施前的
> 事实，保留原样便于对照；P0/P1 的落地形态以「四、分阶段」内的实施注记为准。

## 一、三种清单，互不相通（代码事实）

| # | 清单 | 位置 | 谁读 | 能贡献什么 |
|---|---|---|---|---|
| 1 | 部署级 `extensions.json` | `python-engine/app/plugins/extensions.py:52`（`MANIFEST_NAME`） | 引擎，**启动期**一次 | `tools[]`（`relative/path.py:attr` 引用）+ `routes[]`（挂载点 → 后端） |
| 2 | 内置 `manifest.json` | `bundled/zcode-plugins/manifest.json` | 内置目录加载 | `skills` / `commands` / `mcp` / `ui` 四类**声明** |
| 3 | 市场 catalog `Item` | `internal/market/catalog.go:82` | Go 网关 | 分发**元数据**（`ManifestURL` + `SHA256` + `Signature`） |

三者的差异不是措辞差异，是**结构差异**：

- **版本**：#1 没有版本概念（部署目录里就地覆盖，`_normalize_mount` 只归一化挂载点
  `extensions.py:78`）；#2 用版本化目录 `visualize/0.1.2` 并用 `sha256` 钉住内容
  （`manifest.json` 每个 plugin 一条）；#3 的 `Version` 是**展示字段**，不参与任何校验。
- **来源**：#3 已经在 `catalog.go:94-96` 建立了正确范式 —— `Source` 由加载层填写、
  **不来自条目 JSON**，理由写在注释里：「避免条目自称属于别的源」。这条规则目前
  **只存在于 #3**，#1 和 #2 都没有对应机制。
- **执行方式**：只有 #1 会**执行代码**（`_load_module_within`，`extensions.py:136`，
  从部署目录按文件路径 import，刻意不登记 `sys.modules`）。#2 是纯声明，#3 是纯元数据。

## 二、能力缺口（为什么它「不是一个清单问题」）

部署级扩展能贡献 `tools` 和 `routes`，**不能**贡献 provider、interceptor、theme。
原因不是漏写，而是**这三个东西在引擎里没有可插拔的登记点**：

- provider 目录是 `check_tool_policy_parity.py` 断言的**静态常量**（Go/Python 两侧同构），
  扩展动态注册会立刻让一致性门禁失败；
- interceptor 挂在轮次管线里，是**信任边界内**的代码，与「扩展」的信任模型不同；
- theme 属于前端，进程外扩展根本无法触达。

所以「统一清单契约」只能统一**描述**，统一不了**能力**。这是必须先说清的一件事，
否则会设计出一套「声明支持 provider、实际注册不进去」的假契约。

## 三、设计原则

1. **一种字段语义，三种载体**。统一的是**字段名与含义**，不是文件格式 —— 强行让
   `extensions.json` 与 catalog item 共用一个 schema 只会得到一个谁都不像的超集。
2. **来源不可自报**。把 `catalog.go:94-96` 的规则推广到全部三种：任何清单里的
   `source` / `signed` 字段只由**读取方**填写。
3. **能力显式声明、缺失即拒绝**。清单写 `provides: [tool, route]`，引擎只认这个集合内的
   能力；写了 `provides: [provider]` 而引擎不支持 → **启动期报错**，不静默忽略。
4. **进程内优先**。在「统一契约」落地前不引入进程外运行时：现在的扩展是进程内 import，
   隔离性差但行为确定；先统一描述，再谈隔离。

## 四、分阶段

### P0：统一描述（纯增量，零行为变化）

定义 `ExtensionDescriptor`（Python dataclass + Go struct，字段同名同义）：

```
id, version, source, provides[], entry, integrity{sha256,signature}, requires{}
```

- `extensions.json` → 映射：`id` = 工具名/挂载点，`version` = ""（部署目录无版本），
  `source` = `deployment`，`provides` = 由实际注册的 `tools`/`routes` 反推。
- 内置 `manifest.json` → 映射：`id` = `name`，`version` = `version`，
  `source` = `builtin`，`integrity.sha256` = 现有 `sha256`。
- catalog `Item` → 只映射元数据部分，**不**视为可执行扩展。

**验收**：新增一个诊断端点/函数，能列出全部已加载扩展的 `ExtensionDescriptor`，
三处来源在同一张表里，且 `source` 与 `provides` 与实际注册结果一致。

**实施注记（P0 已落地）**：

| 层 | 文件 | 承担什么 |
|---|---|---|
| 契约（Python） | `app/plugins/descriptor.py` | `ExtensionDescriptor` / `ExtensionIntegrity` / `ExtensionRequires`，未知 `source` 或 `provides` 在构造期即拒 |
| 契约（Go） | `internal/market/descriptor.go` | 同名字段与常量；catalog 条目由 `DescriptorsFromItems` 映射 |
| 登记（Python） | `app/plugins/extension_registry.py` | 部署级（由 `LoadReport.descriptors` 反推）+ 内置包两份来源的汇总 |
| 端点（引擎） | `app/api/internal_diagnostics.py` → `GET /internal/diagnostics/extensions` | 回吐描述 + 两侧能力白名单，读不到以 `detail` 降级 |
| 端点（网关） | `internal/api/extensions_diagnostic.go` → `GET /v1/admin/diagnostics/extensions` | 引擎描述与市场目录合成一张表（`platformReadMW`，与 `diagnostics/summary` 同口径） |

三条实现取舍：

- **`provides` 只由注册结果反推**，从不读清单声明。内置包目录被删 ⇒ 没有 `skill`；
  重复命令被丢弃 ⇒ 只计存活的；后端工厂返回 nil ⇒ 没有 `route`。
- **catalog 条目恒为 `executable=false`**。它是分发元数据，引擎不会加载它；
  把它标成可执行正是"装了却没出现"这类误报的来源。
- **引擎不可达不是 5xx**：缺掉引擎那一半时市场目录仍给结论，并明确 `reachable=false`
  + `detail`，避免"没读到"被读成"没有扩展"。

双侧枚举的一致性由 `scripts/check_tool_policy_parity.py` 的第十个家族断言
（`Sources` / `KnownProvides` / `ExecutableProvides`），不靠自觉。

### P1：`provides` 校验（已实施）

引擎侧在部署级清单里只接受 `{tool, route}`。清单可选地写一行顶层 `provides`：

| 声明 | 结果 |
| --- | --- |
| 不写 | 零行为变化：能力按条目形状推导（`tools` ⇒ `tool`、`backends` ⇒ `route`） |
| `[tool]` / `[route]` / 两者 | 照常加载；描述符的 `provides` 仍由**实际注册结果**反推，不照抄声明 |
| `[provider]` / `[interceptor]` / `[theme]` | **启动期抛 `UnsupportedProvideError`**，错误信息写「该能力尚无登记点」 |
| `[skill]` / `[command]` / `[mcp]` / `[ui]` | 同上，但措辞指出「引擎认得该能力，部署级清单没有它的登记点」（这类由内置包声明，不走 `extensions.json`） |
| 拼错的名字 | 同上，措辞指出「未知能力名」并列出引擎已知能力 |
| 非列表 / 空白条目 | 同上（清单格式错误，不是能力问题） |

`UnsupportedProvideError` 继承 `ExtensionError`，但**刻意不被加载器吞掉**：

- `load_deployment_extensions` 的既有契约是 **fail-soft**（条目级故障记进
  `report.errors` 后继续）。P1 没有推翻它，而是在它之上加了一层**契约级** fail-closed。
  分界是「能不能靠改这一条修好」：handler 路径写错、工厂返回 `None` 能改 ⇒ 跳过该条；
  要求了引擎根本不提供的能力不能改 ⇒ 必须启动失败。
- 三层调用链（`load_deployment_extensions` → `..._from_settings` → `main.py` 的
  `_start_deployment_extensions` → `lifespan`）都不捕获它，所以它真的会让进程起不来。
  `test_settings_path_propagates_unsupported_provide` 钉住这一点。

**不做的理由要写进文档**：静默忽略会让扩展作者以为部署成功（这与 `oauth_flow` 里
「实现了一半的适配层」是同一类缺陷）。跳过一条声明了 `provider` 的清单，等于替作者
做了「这个能力你不需要」的决定，而他明明写了。

**为什么 `provider`/`interceptor`/`theme` 不并入 `KNOWN_PROVIDES`**：后者的两侧同构由
`scripts/check_tool_policy_parity.py` 第十个家族断言，扩它会改动 Go/Python 的共享契约；
而这三类在这里只用于**报错措辞分组**（`_NO_REGISTRATION_POINT`），不改变任何能力集合。

### P2：进程外运行时（前置依赖齐全后单独立项）

只有在 P0/P1 落地、且「扩展可信度」问题（#5 的验收证据）有结论后才启动。
它需要先回答：进程外扩展如何贡献 `tool`（IPC 协议）、如何拿到 workspace（路径授权）、
如何被 host 判定证据（`agentgoal`）。**这三问没有答案，写了也是空壳。**

## 五、待决策

1. `version` 在部署级扩展里是否应该存在（当前部署目录就地覆盖，升级无迹可查）。
2. P1 遇到不支持的能力时，是**启动失败**还是**降级 + 显式警告**？本条与 #5 的
   「fail-closed」原则相关，建议对齐。
3. 是否把内置 `manifest.json` 也纳入 `sha256` 强校验（现在 market 侧已校验，内置侧未校验）。

## 六、与 #1 的关系

`#1` 管**出网**，`#9` 管**能力边界**。两者唯一的交集是 P2：进程外扩展必须有独立的
出网策略。在 `#1` 的 P1（协作式代理）落地前，P2 不做 —— 否则等于给扩展开了一条无策略的出口。
