> 本文件是**当前**规划，取代已完成的 P7 迁移计划（迁移结论见
> [architecture.md](architecture.md) 与 [CHANGELOG.md](../CHANGELOG.md)，施工记录见 git 历史）。
> 修改后请跑 `python scripts/check_doc_links.py`。

# 影子模式配套运行时：按需下载与多环境管理

## 1. 目标

让**影子工作区里能跑真实代码**——Python、Node、JDK——而**不把这些运行时塞进安装包**：

1. 安装包体积与 P7 结束时一致（`-GoOnly` 载荷只剩 `migrations / pg / redis / zcode-plugins`）。
2. 运行时**按需下载**，作为 **GitHub Release 附件**分发；来源可替换为内网镜像。
3. 同一台机器上**并存多版本**（Python 3.11/3.12/3.13、Node 20/22、JDK 17/21），
   由工作区需求决定用哪个，不靠用户手工 `PATH` 折腾。
4. Python 走 **uv 管理**：uv 负责下载 CPython、创建 venv、装依赖；
   每个影子工作区（或项目）有独立的 venv，互不污染。
5. 下载与解包**可校验、可复现、可离线导入**；任何失败都要给出可执行的下一步。

### 非目标

| 不做 | 原因 |
|---|---|
| 在安装包里内置 Python/Node/JDK | 体积与更新频率问题，正是本规划要解决的 |
| 依赖用户系统里已装的 Python/Node/JDK | 版本不可控、路径不确定、无法复现 |
| 用 `nvm-windows` / `pyenv` / `sdkman` 等外部管理器 | 引入额外依赖与交互；我们只需要"目录 + 注入" |
| 支持 Windows 以外的运行时分发 | 当前只交付 Windows 壳（见 [architecture.md](architecture.md)） |
| 静默后台下载大文件 | 几十到几百 MB 的下载必须让用户知情并可暂停 |

## 2. 现状（实测，不是设想）

### 2.1 已有的东西

| 东西 | 位置 | 现状 |
|---|---|---|
| 影子工作区机制 | `internal/isolation/shadow*.go`（10 个文件，约 3 500 行生产代码） | 已实现：路径、克隆、lazy 视图、git worktree、manifest、迁移闸门、配额、对账、应用 |
| 影子配额常量 | `shadowquota.go` | 单项目 5 GiB、全局 20 GiB、TTL 14 天、保留最少 2 GiB 空闲 |
| **按需下载雏形** | `internal/shell/stack/runtimepython.go` | 已实现：`runtime-python.json` 清单（version/platform/url/sha256/size/entry）→ 下载到临时文件 → sha256 校验 → 解压到 staging → 成功后 `rename` 原子替换；已装则直接复用 |
| 运行时目录 | 同上 | `<userData>/runtimes/python/<version>/` |
| venv 模型 | `internal/shell/stack/install.go` | `RuntimeTargets`（core / pageindex）+ `RuntimeRoot`(=`<userData>/local/<rootName>`)、`VenvPython`、`RebindVenvBinding` |
| uv 解析 | `install.go` | `ResolveUv`：先找随包 `<resources>/uv/<platform>/uv.exe`，再找 `<userData>/local/core/bin/uv.exe` |
| Release 流水线 | `.github/workflows/release.yml` | tag 触发，当前只上传 `chiron-desktop.exe` |

`runtimepython.go` 的文件头注释已经写明："nodejs / jdk 只需要换清单与解压格式，
校验逻辑相同"——**本规划就是把它泛化成 `runtime-*` 系列**。

### 2.2 三个关键约束（先记住，否则方案会跑偏）

**① 沙箱环境是白名单，不是继承**

```go
var envAllowlist = []string{
    "PATH", "SYSTEMROOT", "WINDIR", "COMSPEC",
    "TEMP", "TMP", "HOME", "USERPROFILE",
}
```

`tools.SandboxedEnv` 还会**主动剥除** `PYTHONPATH` / `PYTHONHOME` / `PYTHONSTARTUP`
与代理变量。含义：**运行时要生效，必须由我们显式注入**，不能指望宿主环境"自然带上"。
这既是麻烦，也是安全边界——注入必须走受控 overlay，而不是把宿主 env 放行。

**② 安装包已经没有 Python 运行时**

P7 之后 `-GoOnly` 载荷里没有 `python-runtime` / `uv`。所以"知识库检索需要 Python"
这件事今天就是靠**按需下载**解决的雏形在顶；本规划要把它变成通用能力。

**③ 影子工作区有配额与 TTL**

单项目 5 GiB / 全局 20 GiB / 14 天 TTL。运行时**不该计入**影子配额
（运行时是共享的、跨工作区复用的），但 venv 与 `node_modules` **应该**计入——
它们跟项目一起膨胀。这条边界要在实现里写死。

## 3. 术语与目录布局

| 术语 | 含义 |
|---|---|
| **runtime** | 一个可执行的工具链根目录（CPython、Node、JDK、uv 各自算一个） |
| **kind** | 运行时种类：`python` / `node` / `jdk` / `uv` |
| **version** | 具体版本；Python 用 `3.12.9`，Node 用 `22.11.0`，JDK 用 `21.0.5+11` |
| **environment（env）** | 基于某个 runtime 派生出的可运行环境（Python 的 venv；Node/JDK 直接用 runtime 根） |
| **profile** | 一组 runtime 绑定的集合，绑定到项目或影子工作区 |

### 3.1 三层位置（必须分清，否则会互相踩）

| 层 | 路径 | 生命周期 | 谁能写 |
|---|---|---|---|
| **机器级（可选）** | `%PROGRAMDATA%\Chiron\runtimes\` | 长期，安装产品时预置或管理员导入 | 仅管理员；用户只读 |
| **用户级（默认）** | `<userData>\runtimes\` | 长期，按需下载 | 本用户 |
| **派生环境** | `<userData>\envs\` | 中期，profile 存活期 | 本用户 |
| **影子工作区** | `<userData>\shadow\<component>\…`（由 `shadowpaths.go` 决定） | **短期**，TTL 14 天 | 沙箱（受配额约束） |

解析顺序：**机器级只读层 → 用户级 → （都没有）需要下载**。
两级是为了解决多用户重复下载；机器级为只读缓存时，卸载产品不影响它。

用户级默认路径（Windows）：

```
<userData>\local\                      ← local/ 是既有的"本地运行时相关"约定
├── pg\  redis\                        已有本地栈（不动）
├── runtimes\                          ← 共享、跨工作区复用、不占影子配额
│   ├── index.json                      已安装清单（DB 的便携副本）
│   ├── state.json                      状态机快照（P8-2b）
│   ├── python\3.12.9\                 CPython 解包根（含 python.exe）
│   ├── node\22.11.0\                  node.exe + npm + npx
│   ├── jdk\21.0.5_11\                 bin\java.exe（`+` 转 `_`，Windows 目录名安全）
│   ├── uv\0.5.14\                     uv.exe
│   └── components\                     ← 见 §5.11：可独立版本的工具
│       ├── npm\10.9.0\
│       ├── pnpm\9.12.3\
│       └── corepack\0.29.4\
└── envs\                              ← 派生环境（**计**影子配额）
    └── python\<workspace>\<key>\       uv venv 产物（pyvenv.cfg 指向 runtimes\python\<ver>）
```

**为什么挂在 `local/` 下而不是顶层**：旧的按需下载路径是
`<userData>/local/runtimes/python/<version>/`（P7 时期的 `runtimepython.go`），
`local/` 里还放着 `pg`、`redis`。把新的 `runtimes/`、`envs/` 放进同一层，
**旧的已安装运行时天然被包含**，不需要搬迁目录、也不会出现"两处 python"。

为什么 `runtimes/` 与 `envs/` 分开：runtime 可被多个 venv 共享（一份 CPython 供多个
venv 使用是标准做法），而 venv 是项目级的、会装一堆依赖。

### 3.2 三条位置不变量（用测试钉住）

| 编号 | 不变量 | 为什么 |
|---|---|---|
| **L1** | `runtimes/`、`envs/` 与**影子工作区根**路径前缀不相交（互为非祖先） | 若 runtime 落进影子根，5 GiB 配额与 14 天 TTL 会把**共享运行时删掉** |
| **L2** | staging 目录必须与目标**同盘**（`MkdirTemp(filepath.Dir(target))` 已满足） | 跨盘 `rename` 会失败或退化成复制，破坏"原子替换" |
| **L3** | 影子 GC / 配额统计 / TTL 扫描的候选集**不得**包含 `runtimes/`、`envs/` | 同上；并且被引用中的 env 不能被 TTL 单独删除 |

L1 允许"同盘但不同子树"（`C:\…\Chiron\runtimes` 与 `C:\…\Chiron\shadow` 是兄弟）；
禁止的是祖先/后代关系。检查方式：`filepath.Rel` 后判断是否以 `..` 开头。

**跨盘不是问题**：用户把项目放 D: 盘、runtime 在 C: 盘时，PATH 跨盘可执行正常，
只读访问也正常；L2 只约束同一个 runtime 自己的 staging。

## 4. 总体架构

```
                    ┌─────────────────────────────┐
                    │  Release 附件（GitHub）      │
                    │  runtimes/index.json         │
                    │  runtimes/python/*.zip       │
                    │  runtimes/node/*.zip         │
                    │  runtimes/jdk/*.zip          │
                    │  runtimes/uv/*.zip           │
                    └──────────────┬──────────────┘
                                   │ HTTPS（可换内网镜像）
                    ┌──────────────▼──────────────┐
                    │ 下载器 runtimeinstall        │  sha256 校验 / staging / 原子替换
                    │ 断点+重试+进度+离线导入      │  已有雏形：runtimepython.go
                    └──────────────┬──────────────┘
                                   │ 解包到 runtimes/<kind>/<version>/
                    ┌──────────────▼──────────────┐
                    │ 解析器 runtimeresolve        │  需求表达式 → 具体版本
                    │  ^3.12 / >=20 / lts / 21     │  读项目文件 + 锁文件
                    └──────────────┬──────────────┘
                                   │ profile（一组绑定）
                    ┌──────────────▼──────────────┐
                    │ 注入层 runtimeenv            │  受控 overlay：PATH / JAVA_HOME /
                    │  与 tools.SandboxedEnv 协作   │  VIRTUAL_ENV / NODE_HOME / UV_*
                    └──────────────┬──────────────┘
                                   │ 沙箱子进程 env
                    ┌──────────────▼──────────────┐
                    │ 影子工作区（isolation）      │  探测需求 → 绑定 profile → 执行
                    └─────────────────────────────┘
```

## 5. 组件设计

### 5.1 Runtime kind 与 Spec

```go
type Kind string // "python" | "node" | "jdk" | "uv"

type Spec struct {
    Kind     Kind
    Version  string   // 规范化版本："3.12.9" / "22.11.0" / "21.0.5+11" / "0.5.14"
    Platform string   // "windows-x86_64"（与现有 runtime-python 清单一致）
    URL      string
    SHA256   string
    SizeBytes int64
    Entry    string   // 相对根的可执行文件："python.exe" / "node.exe" / "bin/java.exe" / "uv.exe"
    Root     string   // 解包后真正的根（zip 常有一层目录，如 cpython-3.12.9-windows-x86_64-none/）
    Env      map[string]string // 该运行时要求的环境变量（JAVA_HOME 等）
    PathDirs []string           // 需要追加到 PATH 的目录（相对 Root）
}
```

**Entry 与 Root 必须分开**：现有 `runtime-python.json` 的 `entry` 是
`cpython-3.14.4-windows-x86_64-none/python.exe`（含一层目录），而 JDK 的 `bin/java.exe`
同理。混成一个字段会让"解包根"和"可执行文件"语义打架。

**一个 profile 是"多 kind 的向量"，不是一个 kind。** 混合语言项目（Python + Node + JDK
在同一仓库）必须能同时绑定三套运行时，所以绑定模型是：

```go
type RuntimeRef struct {
    Kind    Kind
    Version string
    // Components 是该 kind 下的子组件版本（§5.11），如 node 下的 pnpm 9.12.3
    Components map[string]string
}

type Profile struct {
    Scope     Scope      // workspace | project-root | global
    ScopeID   string
    Runtimes  []RuntimeRef // 按声明顺序，决定 PATH 组装顺序
    EnvDir    string       // envs/<ws>/<profile-key>/，唯一可写处
}
```

`Runtimes` 的**顺序有意义**：它决定 overlay 里 PATH 的拼接顺序，也决定了同名可执行
文件冲突时谁生效（见 §5.12 S5）。

### 5.2 清单与签名

`runtimes/index.json`（发布时生成，随 Release 上传）：

```json
{
  "schema": 1,
  "generated_at": "2026-12-10T12:00:00Z",
  "base_url": "https://github.com/<owner>/<repo>/releases/download/<tag>",
  "runtimes": [
    {
      "kind": "python", "version": "3.12.9", "platform": "windows-x86_64",
      "file": "runtimes/python/cpython-3.12.9-windows-x86_64-none.zip",
      "sha256": "…", "size_bytes": 0, "root": "cpython-3.12.9-windows-x86_64-none",
      "entry": "python.exe", "source": "python-build-standalone"
    }
  ]
}
```

- `base_url` + `file` 拼出真实下载地址；换镜像时只改 `base_url` 或整体替换 index。
- **签名可选**：`index.json.sig`（minisign/ed25519）。默认**强制 sha256 校验**；
  签名作为加固项，是否需要由发布方决定（见 §12 开放问题）。
- 清单里**不允许**出现相对路径以外的 URL 拼接技巧；下载器只接受 https + 白名单主机。

### 5.3 下载器

在现有 `EnsureRuntimePython` 基础上泛化为 `EnsureRuntime(ctx, spec, opts)`：

| 能力 | 要求 |
|---|---|
| 校验 | 下载流边写边算 sha256，不匹配删除临时文件并报错（**已有**） |
| 原子性 | 解包到同盘 staging，成功后 `rename`；失败不留半成品（**已有**） |
| 并发去重 | 同一 `kind+version` 同时只允许一个下载（进程内 `singleflight`） |
| 断点续传 | `Range` + `.part` 文件；服务端不支持时退化为整包重下 |
| 重试 | 指数退避，最多 3 次；401/403 不重试（那是配置问题） |
| 进度 | 事件化：`runtime_download`（kind/version/received/total/phase），前端可显示 |
| 上限 | 单包 ≤ 512 MiB（可配）；防止清单被写坏拖垮磁盘 |
| 镜像 | `CHIRON_RUNTIME_BASE_URL` 覆盖 `base_url`；`CHIRON_RUNTIME_MIRROR_ALLOWED_HOSTS` 收紧 |
| 离线导入 | `ImportRuntime(archivePath, kind, version)`：本地 zip 走同一条校验+解包路径 |
| 暂停/取消 | 遵循 ctx；取消后保留 `.part`（下次续传）或清理（可配） |

### 5.4 存储与配额边界

| 项 | 是否计入影子配额 | 理由 |
|---|---|---|
| `runtimes/`（含 `components/`） | **不计** | 共享资源，多个工作区复用同一份 |
| `envs/<profile>/`（venv、npm-global） | **计入** | 跟项目一起膨胀，会占满影子配额 |
| 影子工作区里的 `node_modules/`、`.venv/` | **计入** | 属于该项目的一次性产物 |

`index.json`（便携副本）与 DB（权威）双写：DB 用于查询统计，`index.json` 用于
换机/离线导入。回收与引用计数见 §5.10。

### 5.5 版本解析

需求表达式（尽量小，不引入 semver 库）：

| 写法 | 语义 |
|---|---|
| `3.12` / `3.12.9` | 精确或前缀匹配（`3.12` → 最高的 3.12.x） |
| `^3.12` | 兼容范围（`>=3.12 <4`） |
| `>=20`、`<21` | 比较 |
| `lts`（仅 node） | 取清单里标了 `lts: true` 的最新一个 |
| `system` | 用 PATH 里已有的（**仅允许在用户显式请求时**，默认禁用） |

来源优先级：

1. **项目声明文件**：`.python-version`、`.nvmrc`/`.node-version`、`.java-version`、
   `runtime.txt`、`package.json` 的 `engines`、`pyproject.toml` 的 `requires-python`、
   `pom.xml`/`build.gradle` 的 `sourceCompatibility`
2. **工作区配置**：`.chiron/runtimes.json`（显式绑定，最高优先级覆盖探测结果）
3. **全局默认**：设置页里的默认版本
4. 都没有 → 不给绑定（执行时用沙箱原有 PATH），并提示"未检测到运行时需求"

解析结果写进**锁文件** `<workspace>/.chiron/runtimes.lock.json`，实现可复现：
同一锁文件在另一台机器上解出同一版本（若该版本已下架，报错而不是悄悄换版本）。

### 5.6 环境注入（与沙箱白名单协作）

这是最容易做错的一层。原则：**白名单不放宽，overlay 显式构造**。

```
最终 env = SandboxedEnv(base, workspace, tmp, networkPolicy)   ← 现有逻辑不动
         ⊕ runtimeOverlay(profile)                              ← 新增，受控
```

`runtimeOverlay` 只做三件事：

1. `PATH` 前置（不是追加）：`<runtime>/bin`、`<runtime>`、`<env>/Scripts`
2. 显式变量：`JAVA_HOME`、`VIRTUAL_ENV`、`UV_PYTHON_INSTALL_DIR`、`NODE_HOME`、
   `NPM_CONFIG_PREFIX`（指向 `<env>/npm`，避免写全局）
3. **清除**会破坏可复现性的变量：`PYTHONPATH`、`PYTHONHOME`、`NODE_OPTIONS`
   （保持现有"剥离"策略，overlay 不把它们加回来）

**路径必须落在受信任根内**：overlay 里的每个目录都要过 `isPathWithin(runtimeRoot)`，
防止工作区里的 `.chiron/runtimes.json` 写一个 `C:\Windows` 进来。

#### 5.6.1 影子模式下"能否保证正确运行"：现状是**没有保证**

实测口径（`grep ErrPathEscapes`、`grep isPathWithin`）：

| 环节 | 现在有没有校验 | 后果 |
|---|---|---|
| 文件工具（read/write/edit/delete/grep） | **有**：`Executor.Resolve` 只允许工作区内路径，越界报 `ErrPathEscapes` | 正确 |
| **命令执行（`execute_command`）** | **没有任何可执行文件位置校验**：只把 env（含 PATH）交给子进程 | runtime 写进 PATH 后"能跑"，但**是碰巧能跑** |
| 影子 lazy / 物化 | runtime 在影子根外，不参与物化 | 安全（前提是 L1 成立） |
| 影子配额 / TTL | 若 runtime 被放进影子根，会被当工作区内容删除 | 依赖 L1 |

所以"影子模式下的正确运行"不能靠现状，要落成一组**可执行校验 + 不变量**：

| 编号 | 不变量 | 违反时的行为 |
|---|---|---|
| **R1** | overlay 的每个路径 ∈ `runtimes/` ∪ `envs/`，且已存在、可执行 | **拒绝执行**（fail-closed），返回 `runtime_invalid` |
| **R2** | 注入前做一次 `Preflight(profile)`：入口文件存在 + 版本与锁一致 + L1 成立 | 失败返回 `runtime_unavailable` + 建议动作，**不执行命令** |
| **R3** | 写入重定向：`NPM_CONFIG_PREFIX`、`UV_CACHE_DIR`、`PIP_CACHE_DIR`、`GOPATH`（若将来支持）全部指向 `envs/` 或工作区内 | 不允许命令写 `runtimes/`（只读层） |
| **R4** | 升级/卸载前检查占用：被引用的 runtime 拒绝删除；被进程占用的（Windows 无法 rename/delete 的 exe）返回 `runtime_in_use` | 不产生"半删"目录 |
| **R5** | 升级**不原地覆盖**：总是解包到新的版本目录，绑定切换后才回收旧版本 | 避免替换正在使用的 DLL/exe 失败 |
| **R6** | 执行结果回灌**环境摘要**：解释器绝对路径、profile id、venv 路径、`JAVA_HOME`、生效的 kind/version | 让 agent 能自修（否则 `ModuleNotFoundError` 时它无从判断装到哪） |
| **R7** | `runtimes/` 在启动后就当作**只读**：任何写入尝试都应被我们自己拦住（日志 + 报错），而不是等 Windows 报权限错 | 问题可归因 |

**R6 不是可选项**。agent 的循环是"执行 → 读错误 → 修正"；只给 `stderr` 不给环境
上下文，它会把"装错地方"误判成"包不存在"，然后反复 `pip install` 同一个包。

#### 5.6.2 影子 lazy 模式下的额外检查

lazy 模式下工作区文件按需物化，因此：

1. **命令的 cwd 仍必须是影子根**（现状如此），runtime 只出现在 PATH，不进入 cwd 搜索。
2. 若 agent 在工作区里写 `pyproject.toml` 并跑 `uv sync`，产物必须落在 `envs/`，
   **不能**写回影子工作区（否则每次物化都要重装）。做法：`UV_PROJECT_ENVIRONMENT`
   显式指向 `envs/python/<profile>/venv`。
3. 影子工作区被回滚（检查点还原）时**不触碰** `envs/`：venv 属于"能力"侧，不属于
   "改动"侧——这条与 §3.1 的生命周期分层一致。

### 5.7 Python 多环境（uv）

| 步骤 | 命令 | 说明 |
|---|---|---|
| 取 uv | 先找 `<userData>/runtimes/uv/<ver>/uv.exe`，再找随包，最后走下载 | uv 本身也是一个 runtime |
| 装 CPython | **优先用 `uv python install --install-dir=<userData>/runtimes/python`** | 若可用则不必自己托管 zip；否则回落到 §5.3 的 zip 下载 |
| 建 venv | `uv venv --python <runtime>/python.exe <userData>/envs/python/<profile>/venv` | venv 与 runtime 解耦，可重建 |
| 装依赖 | `uv sync` / `uv pip install -r requirements.txt` | 装到该 venv，不写全局 |
| 复用 | venv 的 `pyvenv.cfg` 指向 runtime 路径（现有 `RebindVenvBinding` 已处理重绑） | runtime 升级后 venv 需重建或重绑 |

**为什么两种路径都要**：`uv python install` 省事，但它自己去外网拉；
企业内网环境下我们要能"用我们发布在 Release 上的 zip"。两条路都走同一套校验。

### 5.8 Node 多环境

- 形态：官方 win-x64 zip（`node.exe` + `npm.cmd` + `node_modules/npm`）解包即用。
- "nvm 语义"用**目录 + overlay** 实现，不装 nvm-windows：
  版本目录互不干扰，PATH 指向所选版本。
- npm 全局装包：`NPM_CONFIG_PREFIX` 指向 `<envs>/node/<profile>/npm-global`，
  避免污染共享 runtime 目录（多个 profile 共用 runtime 时这是必须的）。
- 只支持 win-x64（当前交付形态）；arm64 留作后续。

### 5.9 JDK

- 形态：Temurin（或内网镜像的等效发行版）win-x64 zip，解包即用。
- 注入：`JAVA_HOME=<runtime root>`、`PATH` 前置 `<runtime>/bin`。
- 不提供 `gradle`/`maven` 的自动安装（它们通常由项目 wrapper 自带：
  `gradlew` / `mvnw`）；只在文档里说明。

### 5.10 后台运行时管理（多版本共存）

"并存"只是结果，后台需要一套状态机与协调机制：

#### 状态机

```
available ──install──► downloading ──► verifying ──► installed
                            │              │           │
                            └──fail────────┴──fail─────┤
                                                       ▼
                                                    broken ──repair──► downloading
installed ──(文件缺失/校验不符)──► broken
installed ──uninstall(无引用)──► (删除)
installed ──uninstall(有引用)──► 拒绝（除非 force，且同时把引用置 broken）
```

`state.json` + DB 双记录（DB 权威）。启动时**不做全量 sha256 校验**（几百 MB 太慢），
只校验：入口文件存在 + 记录的大小 + mtime；全量校验按需触发（"验证"按钮 / repair）。

#### 引用计数与回收

| 机制 | 规则 |
|---|---|
| 引用来源 | `runtime_bindings`（scope: workspace / project / global） |
| 卸载 | 有引用 → 拒绝；`force` → 删除并把这些绑定标记为 `broken`，下次执行要求重装 |
| 回收（磁盘） | 仅当剩余空间 < 阈值（默认 2 GiB）触发；按 `last_used_at` 最久优先；跳过 `in_use` 与有引用的 |
| 孤儿 env | 绑定消失后，env 目录在 TTL 到期后删除；runtime 保留 |

#### 并发与多实例

| 场景 | 做法 |
|---|---|
| 同一 runtime 被两个任务同时要求 | 进程内 `singleflight` 合并成一个下载 |
| 同一台机器跑两个 Chiron 实例 | `runtimes/.lock`（跨进程文件锁）+ 目标已存在即复用 |
| 同一 profile 两个任务同时装依赖 | `<envs>/<profile>/.install.lock`，第二个等待并给"正在安装"事件 |
| 替换/删除正在进行 | Windows 下被占用即失败：返回 `runtime_in_use`，不重试（重试也不会成功） |

#### 一致性自检

`RepairCheck()` 的判定顺序：入口缺失 → broken（重下）；大小不符 → broken（重下）；
版本与 index 不符 → broken（提示 index 已更新）；目录不可读 → broken（权限问题，
提示不要放在只读卷）。

#### 管理面

| 端点 | 作用 |
|---|---|
| `GET /v1/runtimes` | 已安装（kind/version/大小/最后使用/引用数）+ 可用（index 里有但未装） |
| `POST /v1/runtimes/{kind}/{version}/install` | 下载安装（进度事件 `runtime_download`） |
| `DELETE /v1/runtimes/{kind}/{version}` | 卸载（有引用拒绝；`?force=1` 强制） |
| `POST /v1/runtimes/{kind}/{version}/verify` | 全量校验并修复 |
| `POST /v1/runtimes/import` | 离线 zip 导入 |
| `GET /v1/runtimes/disk` | 占用统计 + 水位 + 可回收量 |

### 5.11 运行时子组件的版本管理

**一个"能用的环境"不等于一个 runtime。** 只记 `node=22` 不足以复现：

| kind | 根组件（runtime） | 子组件（可独立版本） |
|---|---|---|
| python | CPython 3.12.9 | pip / setuptools / wheel / uv；**项目依赖集**由 `uv.lock` 决定 |
| node | node 22.11.0 | npm（随包但有独立版本）/ corepack / **pnpm 或 yarn 本体** |
| jdk | Temurin 21.0.5+11 | 无（构建工具由项目 wrapper 提供） |
| 通用 | — | 项目侧 wrapper：`gradle-wrapper.properties` 的 distributionUrl、`.mvn/wrapper` 版本 |

#### 两层模型

```go
type Component struct {
    Kind    Kind    // 归属 runtime 种类
    Name    string  // "pnpm" / "npm" / "corepack" / "pip" / "uv"
    Version string
    SHA256  string
    Entry   string
}
```

- runtime 与 component 分别登记、分别校验、分别可升级。
- 一个 runtime 可以带多个 component（node 22 可带 pnpm 9.12 或 9.13）。
- component 装到 `runtimes/components/<name>/<version>/`，通过 `corepack enable` 或
  直接 PATH 暴露。

#### 环境快照（可复现的单位）

锁文件存**完整环境**，不只存 runtime 版本：

```json
{
  "schema": 1,
  "profile": "proj-a",
  "runtime": { "kind": "node", "version": "22.11.0" },
  "components": {
    "npm": "10.9.0",
    "pnpm": "9.12.3",
    "corepack": "0.29.4"
  },
  "project": {
    "manager": "pnpm",
    "lock_file": "pnpm-lock.yaml",
    "lock_sha256": "…"
  }
}
```

这就是"两天后重跑同一任务仍得到同一环境"的凭据。运行时下架或缺 component 时，
**报错并列出可用版本**，不静默替换。

#### 升级策略

| 变更 | 影响 | 处理 |
|---|---|---|
| component 小版本升级（pnpm 9.12 → 9.13） | runtime 不变 | 直接切换绑定，无需重建 venv |
| runtime 升级（node 22 → 24） | 需要新的 env | 新建 profile 指向新 runtime；旧 profile 保留直到重新解析 |
| runtime 补丁（22.11.0 → 22.11.1） | venv 的 `pyvenv.cfg`/`NODE_HOME` 指向 | Python 用现有 `RebindVenvBinding` 重绑；Node 直接换 PATH |
| 项目 wrapper 声明了构建工具版本 | 以项目为准 | 我们不覆盖；探测后写进锁文件的 `project` 段 |

**冲突优先级**：项目声明（wrapper / lock / engines）> 工作区 `.chiron/runtimes.json`
> 全局默认。可复现优先于"用户偏好"。

### 5.12 隔离模型与五个污染场景

团队模式下多个用户共用一个 Chiron 进程（同一 OS 账户），隔离**不能靠文件权限**，
只能靠"什么可变、什么不可变"的分层。这是本节的全部内容。

#### 5.12.1 三层可变性

| 层 | 位置 | 可变性 | 谁写 | 装什么 |
|---|---|---|---|---|
| runtime | `runtimes/<kind>/<ver>/`（机器级 + 用户级） | **不可变**（sha256 定版） | 仅安装/预置 | 只有编译器/解释器本体，**没有任何依赖** |
| env | `envs/<scope>/…` | 可写、可丢弃 | 该作用域的安装动作 | 全部依赖（venv site-packages、npm-global） |
| 影子工作区 | `shadow/<component>/…` | 可写、TTL 回收 | agent | 项目文件 + 项目自带 `node_modules` |

**关键结论：共享 runtime 之所以安全，是因为依赖不装在 runtime 里。**
可被污染的唯一途径是"往 runtime 目录写"——所以只要把包管理器全部重定向（R3）、
且在使用期校验 runtime 未被改动（Preflight），跨用户污染就不存在。

#### 5.12.2 五个场景的答案

| # | 场景 | 机制 | 失败时 |
|---|---|---|---|
| 1 | 用户 A 两个项目依赖版本不同 | 两个 `project-root` 作用域 → 两个 env 目录 → 两个 `pyvenv.cfg` **指向同一份 runtime**（省盘），site-packages 各自独立 | 若某项目的锁无法满足 → 报错并列出可用版本，不静默复用另一项目的 env |
| 2 | B 的影子升级依赖，是否影响 C | 作用域键里**没有"用户"这一维**：默认只到 workspace / project-root。B 与 C 不同 workspace → 各自 env，互不影响 | 若 B、C 在**同一 workspace** 协作 → 共享该 workspace 的 env，此时影响是**预期内**的：变更前加 env 文件锁、写审计、向在线成员发 `environment_changed` 事件 |
| 3 | D 的 multi-root 项目依赖混乱 | 每 root 一个 profile（§6.1）；cwd **最长前缀**归属；锁文件按 root 存 | cwd 不属于任何 root → 用 workspace 默认 profile 并**在结果里注明**（不能装作命中了） |
| 4 | E 的混合语言项目 | Profile 是**多 kind 向量**（§5.1），PATH 按声明顺序确定性拼装，同名冲突写进环境摘要 | 缺少某个 kind 的 runtime → 该 kind 的命令返回 `runtime_required`（带 source），其余 kind 仍可用 |
| 5 | F 引用了机器级已装但被管理员禁用的版本 | **策略层优先于物理可用**（§5.12.3）：解析候选先过滤 `disabled/revoked`，命中被禁版本直接 fail-closed | 返回 `runtime_blocked`，列出：锁文件要求的版本、被禁原因、可用的替代版本；**不自动换版本** |

第 2 条要特别说清：**"同一 workspace 共享 env" 是特性不是缺陷**——团队成员在同一项目
里就应该看到同一套依赖，否则"在我机器上能跑"会变成"在同一个人另一个会话里能跑"。

第 5 条的"标记为未安装"与"禁用"在实现上是同一个状态：目录可能还在磁盘上，但
**不许执行**。物理存在不等于可用。

#### 5.12.3 策略层（服务端下发）

团队模式下"哪些运行时允许用"是**策略**，不是本地文件：

```
runtime_policy（按 tenant / 全局）
├── allowed:  [ {kind, version 范围} … ]      白名单（空 = 不限）
├── disabled: [ {kind, version} … ]           禁用（优先于 allowed）
└── required_min: { python: "3.11", node: "20" }   最低版本（安全基线）
```

解析顺序：`候选 ← 需求解析` → 过滤 `disabled` → 过滤 `required_min` 不满足 →
若 `allowed` 非空则再取交集 → 有解则绑定，无解则 `runtime_blocked`。

策略随心跳下发并缓存；**离线时用最后一次的策略**（不是"无策略 = 全部允许"）。
策略变更后，已绑定的 profile **不自动重建**，但下一次 `Preflight` 会失败并提示。

#### 5.12.4 隔离不变量（S1–S7，每条都要有测试）

| 编号 | 不变量 |
|---|---|
| **S1** | runtime 目录在使用期不可被写：包管理器全重定向（R3）+ Preflight 校验未变化 |
| **S2** | env 作用域键不含"用户"维；只有显式 `global` 才跨 workspace |
| **S3** | 同一 env 的依赖变更必须：文件锁 → 原子（staging + rename）→ 审计 → 通知在线成员 |
| **S4** | multi-root 按**最长前缀**归属；锁文件按 root 存放 |
| **S5** | PATH 组装确定性：同一 profile 每次结果一致；同名冲突可见（摘要 + 日志） |
| **S6** | 策略优先于物理可用：`disabled/revoked` 的 runtime 即使目录完整也拒绝执行 |
| **S7** | 影子 TTL/GC 不触碰 `runtimes/`、`envs/`；env 回收只看引用计数 |

## 6. 与影子模式的集成

```
影子工作区创建/首次执行
  → 探测需求（§5.5 的文件优先级）
  → 解析版本（本地已装则直接命中，否则进入"待下载"）
  → 按需下载（用户确认后；进度事件；失败给可执行提示）
  → 生成/更新 profile 与锁文件
  → 执行命令时注入 overlay（§5.6）
```

要点：

| 决定 | 说明 |
|---|---|
| 下载由谁触发 | **首次执行需要该运行时的命令时**触发；也可在设置页手动预装 |
| 是否阻塞命令 | 未装时**不执行**，返回明确错误（`runtime_required` + 建议动作），不"先跑失败再说" |
| 多工作区共享 | runtime 共享；venv 按 profile 隔离；两个项目要求同版本时复用同一 runtime |
| 影子配额 | runtime 不计；venv/node_modules 计入（避免"运行时不占地方"造成误判） |
| TTL 清理 | 清理影子工作区时**不删 runtime**；只删 venv（若该 profile 不再被引用） |
| 并发 | 同一 runtime 下载去重；同一 venv 同时只允许一个依赖安装（文件锁） |

### 6.1 作用域键：隔离靠这个，不靠目录名

| 场景 | profile 作用域键 | env 路径 |
|---|---|---|
| 单根项目 | `project-root` = 工作区根 | `envs/<workspace>/<root-hash>/` |
| **multi-root / monorepo** | 每个 root 一个：`project-root` = 该 root 的规范路径 | `envs/<workspace>/<root-hash>/` × N |
| 工作区默认（无声明） | `workspace` | `envs/<workspace>/default/` |
| 显式全局（需 opt-in） | `global` | `envs/_global/` |

**multi-root 的归属判定**（用户 D 的场景）：

1. 命令的 cwd → 在所有已声明 root 中取**最长前缀匹配**（最深的那个）。
2. 不在任何 root 内 → 用工作区默认 profile，并在结果里注明"未命中 root，使用默认环境"。
3. 锁文件按 root 存放：`<root>/.chiron/runtimes.lock.json`（不是工作区唯一一份）。
4. 显式映射：工作区根 `.chiron/runtimes.json` 支持
   `{"roots": {"services/api": {...}, "web": {...}}}`，路径相对工作区根。

为什么"最长前缀"：monorepo 里 `services/api` 与 `services/api-common` 相邻，
`api-common` 下执行命令时不能命中山 `api` 的那一套。

**PATH 组装（用户 E 的混合语言场景）**：

```
PATH = 项目内工具目录（若有，如 node_modules/.bin）
     + 按 Runtimes 声明顺序：每个 kind 的 PathDirs（runtime）→ env 的 bin
     + 原有 PATH（沙箱白名单里那部分）
```

- 顺序**确定性**：同一份 profile 每次拼出的 PATH 完全一致（可复现）。
- 同名冲突**可见**：拼装后若 `python`/`node`/`java` 出现多次，取第一个但把被遮蔽的
  路径写进环境摘要（R6）并打日志，让 agent 知道"还有另一个 python 在 PATH 后面"。
- **不追加系统 PATH 里的运行时**：沙箱原有 PATH 保留在末尾，作为最后兜底。

## 7. 分发与发布

### 7.1 附件命名规范

```
runtimes/index.json
runtimes/python/cpython-<version>-windows-x86_64-none.zip
runtimes/node/node-v<version>-win-x64.zip
runtimes/jdk/temurin-<version>-windows-x64.zip
runtimes/uv/uv-<version>-windows-x64.zip
```

`file` 字段与 zip 内一层目录（`root`）都要在 index 里写明，避免"解包后发现多一层目录"。

### 7.2 发布流水线改动

`release.yml` 增加一个 **不依赖仓库内大文件** 的 job：

1. 从上游官方源下载各 runtime（固定版本 + 固定 URL + 固定 sha256，写在
   `scripts/runtimes/manifest.yaml` 里，**入库**）
2. 重打包为统一 zip（去掉不需要的目录，例如 Python 的 `__pycache__`、JDK 的 `jmods`）
3. 计算 sha256，生成 `runtimes/index.json`
4. 作为 Release 附件上传

好处：仓库里只有**清单**（几 KB），二进制在 Release 上；发布可复现（URL 与
sha256 都固定）。

### 7.3 体积预算

| runtime | 预算（压缩后） | 备注 |
|---|---|---|
| CPython 3.12（精简） | ~10 MB | 参考 P7 记录：随包 CPython 37 MB 原始 / 8.1 MB 压缩 |
| uv | ~9 MB | 参考 P7 记录：uv.exe 30.3 MB 原始 / 9.0 MB 压缩 |
| Node 22 win-x64 | **由发布 job 实测** | 本机拿不到（见下）；`build_runtime_index.py` 下载后写入 `size_bytes` |
| JDK 21 win-x64 | **由发布 job 实测** | 同上 |

**不在文档里猜数字**，也**不写没有来源的数字**。已知的两条来自 P7 的实测记录
（CPython 与 uv 曾在安装包内，量过原始与压缩后大小）；Node/JDK 没量过，
所以标"由发布 job 实测"——第一次开启 `PUBLISH_RUNTIMES` 时，
`dist/runtimes/index.json` 里的 `size_bytes` 就是答案，直接抄回来即可。

若届时超预算，砍的顺序：JDK → JRE 级镜像（去掉 `jmods`/`include`）→
Node 去掉 `node_modules/npm` 之外的非必需文件 → Python 去掉 `__pycache__`/`test`。

## 8. 安全

| 面 | 要求 |
|---|---|
| 传输 | 仅 https；`CHIRON_RUNTIME_MIRROR_ALLOWED_HOSTS` 收紧可信主机 |
| 完整性 | sha256 强制校验（不匹配即删）；签名作为加固项 |
| 来源 | 只从 index.json 的 `file` 取，不接受任意 URL 参数 |
| 解包 | 防 zip-slip（拒绝 `..`、绝对路径、符号链接）；限制解包总大小与文件数 |
| 执行 | runtime 目录**只读**使用；npm/pip 全局安装改写到 `envs/` 下 |
| 注入 | overlay 路径必须落在 `runtimes/`、`envs/` 根内（R1）；执行前 `Preflight` fail-closed（R2）；写入重定向（R3） |
| 位置 | 运行时与影子根路径不相交（L1）、GC 候选集排除（L3）、升级不原地覆盖（R5）、占用检查（R4） |
| 审计 | 每次下载/导入写一条审计记录（谁、什么时候、哪个版本、校验值） |
| 知情 | 大于 50 MiB 的下载必须先让用户确认（默认） |

## 9. 分阶段计划

| 阶段 | 内容 | 验收 |
|---|---|---|
| **P8-0** 测量与定型 | 实测 Node/JDK 体积；确认上下载源与固定 URL；敲定 index.json 结构 | 预算表填上真实数字；index schema 冻结 |
| **P8-1** 泛化下载器 | `EnsureRuntime` + `Spec` + kind；把 `EnsureRuntimePython` 改为调用它（行为不变） | 原 runtime-python 用例全绿；新增 node/jdk 的 manifest 解析与 zip-slip 用例 |
| **P8-2** 存储与解析 | `runtimes/`、`envs/` 布局；`index.json` 本地副本；DB 表 `runtime_installs`；版本解析 + 锁文件 | 同一需求在两条路径（已装/未装）解析出同一版本；锁文件可复现 |
| **P8-2b** 后台管理 | 状态机（`state.json` + DB）、引用计数、并发锁、一致性自检、水位回收、`/v1/runtimes` 五个端点 | 有引用的 runtime 拒绝卸载；两个实例同时安装只下一次；入口被删后 `verify` 能判 broken 并修好 |
| **P8-3** 注入层与保证 | `runtimeOverlay`；与 `SandboxedEnv` 合并；**R1–R7 七条不变量**（§5.6.1）；`Preflight` fail-closed；**R6 环境摘要回灌** | 未绑定 profile 时命令环境与今天**逐字节一致**（回归测试）；绑定后三条命令正确；把 overlay 指向工作区外/不存在的路径必须被拒绝；执行结果含解释器与 profile |
| **P8-3b** 位置不变量 | L1–L3 三条（§3.2）：路径不相交检查、同盘 staging、GC 候选集排除 | 构造"runtime 落在影子根内"的配置 → 启动即报错；影子 GC 跑完 runtime 仍在 |
| **P8-3c** 策略层 | `runtime_policy`（allowed / disabled / required_min）、随心跳下发与缓存、解析时过滤、`runtime_blocked` | 禁用某版本后：目录仍在但执行被拒绝；离线时沿用最后一次策略；策略变更不自作主张换版本 |
| **P8-4** 影子集成 | 需求探测、按需下载事件、`runtime_required` 错误、配额与 TTL 联动、**S2/S7 不变量** | 新建影子工作区跑 `python -c` 在未预装时给出可执行提示并下载成功；并存两个不同 Python 版本的项目同时可用；两个 workspace 的 env 互不可见 |
| **P8-4b** 多根与混合语言 | 多 kind profile、multi-root 最长前缀归属、按 root 的锁文件、确定性 PATH 组装与冲突可见（S4/S5） | monorepo 两个子根各用不同 Python 版本互不干扰；混合语言项目 `python`/`node`/`java` 三条命令同时正确；PATH 冲突出现在环境摘要里 |
| **P8-5** Python 多环境 | uv 接入；`uv venv` 每 profile；依赖安装走 uv | 两个项目要 3.11 与 3.12 并存互不影响 |
| **P8-5b** 子组件版本 | runtime/component 两层模型（§5.11）；`components/` 目录；Environment Manifest 锁文件；`corepack`/`pnpm` 独立版本 | 同一 node 22 能挂 pnpm 9.12 与 9.13 两个 profile；锁文件能复现 `node+npm+pnpm` 三元组 |
| **P8-6** 发布 | `scripts/runtimes/manifest.yaml`；`release.yml` 附件 job；文档与设置页 | tag 发布后能从 Release 装上 node/jdk/python；离线导入可用 |

顺序理由：P8-1/2 是纯后端、可单测；P8-3 会碰执行路径，风险最高，所以放在有
P8-1/2 的地基之后；**P8-3b 必须紧跟 P8-3**——位置不变量一旦不成立，"保证正确运行"
就是空话（runtime 落进影子根会被 TTL 删掉）；P8-4 才接影子；P8-5/5b 的 uv 与
子组件依赖外网与组合行为，放后面便于单独验证。

**每个阶段的验收都必须包含一条"不变量测试"**（L1–L3 / R1–R7 / S1–S7），而不是只测
happy path：这一层一旦漏，坏的是"隔离"和"可复现"两个承诺。

`P8-4b` 排在 `P8-4` 之后而不是之前：多根与混合语言是"作用域与 PATH 的组合复杂度"，
它依赖 `P8-4` 已经跑通单根单语言的端到端；先简单后复杂，出问题时能确定是哪一层。

### 9.1 实施进度

| 阶段 | 状态 | 交付物 / 证据 |
|---|---|---|
| P8-0 测量与定型 | ⚠️ **部分完成** | 能做的都做了：`node 22.11.0` 的 URL 与官方 sha256 已在线核对（写进 `manifest.yaml` 注释）。**体积无法实测**：本机到 `api.github.com` / `api.adoptium.net` 不通，`nodejs.org` 的 `index.json` 不含文件大小。结论：体积由第一次开 `PUBLISH_RUNTIMES` 的发布 job 实测（`build_runtime_index.py` 下载后算 `size_bytes`），那才是最权威的数字 |
| P8-1 泛化下载器 | ✅ | `internal/runtime`：`kind.go` / `extract.go` / `install.go` |
| P8-2 存储与解析 | ✅ | `layout.go` / `version.go` / `lockfile.go` / `index.go` + `migrations/sql/0027`（真库跑通） |
| P8-2b 后台管理 | ✅ | `state.go` / `inflight.go` / `manager.go` + `internal/api/runtimes.go` 五个端点（10 条端点测试） |
| P8-3 注入层与保证 | ✅ | `overlay.go` / `preflight.go` + `tools.Executor.RuntimeEnv`（未绑定时零变化） |
| P8-3b 位置不变量 | ✅ | `invariants.go`（L1/L2/L3 + `runtimes-copy` 误判防护） |
| P8-3c 策略层 | ✅ | `policy.go`（allowed / disabled / required_min，缓存两种缺失语义） |
| P8-4 影子集成 | ✅ | `detect.go` / `resolve.go` / `integration.go`（端到端跑真子进程） |
| P8-4b 多根与混合语言 | ✅ | `roots.go` + `SessionOptions.Root`（最长前缀归属、每根独立 profile） |
| P8-5 Python 多环境 | ✅ | `pythonenv.go`（uv 优先 + `python -m venv` 回落） |
| P8-5b 子组件版本 | ✅ | `Spec.Name` + `Layout.ComponentDir` + `Manifest.LookupComponent` |
| P8-6 发布 | ✅ | `scripts/runtimes/manifest.yaml`、`scripts/build_runtime_index.py`、`release.yml` 的 `runtime-assets` job |

### 9.2 实施中确认的几件事（与最初设计的差异）

| 项 | 最初设计 | 实际落地 | 原因 |
|---|---|---|---|
| runtime 根目录 | `<userData>/runtimes` | **`<userData>/local/runtimes`** | 旧的按需下载已经在 `local/runtimes/python`，`local/` 也是既有约定（pg/redis）；放同层让**已装的运行时不被重下** |
| 发布 job 是否总跑 | 每次 tag 都发布附件 | **`if: vars.PUBLISH_RUNTIMES == 'true'`** | 上游是几十到几百 MB 的第三方下载，限流/改版会让 job 失败；不该因此阻断产品发布 |
| sha256 从哪来 | 清单里写死 | **由 `build_runtime_index.py` 下载后计算** | 手抄 64 位哈希抄错一个字符会让全线校验失败，且极难定位 |
| `Preflight` 的路径边界 | 所有路径型变量都要在受信根内 | **区分执行类与写入类** | R3 要求把 `PIP_CACHE_DIR` 等重定向到工作区；不区分的话 R1 与 R3 互相矛盾 |
| 同名可执行文件冲突 | 未考虑 | **`detectShadowed` + 摘要回灌** | 混合语言项目里两个 kind 都提供 `python` 时，agent 会把"版本不对"读成"装错了" |

### 9.3 契约（改动时必须同步两处）

1. **`index.json` ↔ Go `Spec`**：字段是 snake_case，Go 侧必须有 json tag。
   没有 tag 时 `path_dirs` / `size_bytes` 会被**静默丢弃**。
   钉住它的是 `internal/runtime/manifest_contract_test.go`（其中一条会真的
   调用 `build_runtime_index.py` 生成 index，再让 Go 解析）。
2. **`state.json` / `policy.json` / `runtimes.lock.json`**：schema 字段不符直接拒绝，
   不做"尽力解析"——错着读比读不出来更危险。

## 10. 数据模型## 10. 数据模型

**实际定义以迁移文件为准**：[`migrations/sql/0027_runtime_installs.sql`](../migrations/sql/0027_runtime_installs.sql)。
下面是摘要（字段语义），改了 SQL 记得同步这里；反之亦然。

```sql
-- 已安装的运行时（权威记录；index.json 是可移植副本）
CREATE TABLE runtime_installs (
    id            uuid PRIMARY KEY,
    kind          text NOT NULL,          -- python | node | jdk | uv
    version       text NOT NULL,
    platform      text NOT NULL,
    root_path     text NOT NULL,
    entry_path    text NOT NULL,
    sha256        text NOT NULL,
    source_url    text NOT NULL,
    size_bytes    bigint NOT NULL,
    installed_at  timestamptz NOT NULL,
    last_used_at  timestamptz,
    UNIQUE (kind, version, platform)
);

-- 绑定（profile）：某个工作区/项目**根**用哪些 runtime（多 kind = 多行）
CREATE TABLE runtime_bindings (
    id            uuid PRIMARY KEY,
    scope_kind    text NOT NULL,          -- workspace | project-root | global
    scope_id      text NOT NULL,          -- project-root 时是 root 的规范路径
    kind          text NOT NULL,          -- python | node | jdk | uv
    version       text NOT NULL,
    components    jsonb NOT NULL DEFAULT '{}',  -- 该 kind 的子组件版本
    position      int  NOT NULL,          -- 声明顺序，决定 PATH 拼装次序
    created_at    timestamptz NOT NULL,
    UNIQUE (scope_kind, scope_id, kind)
);

-- 策略：团队模式下"哪些运行时允许用"由服务端下发
CREATE TABLE runtime_policy (
    id            uuid PRIMARY KEY,
    tenant_id     text NOT NULL DEFAULT '',
    kind          text NOT NULL,
    version       text NOT NULL,
    state         text NOT NULL,          -- allowed | disabled | required_min
    note          text,                   -- 禁用原因（会显示给用户）
    updated_at    timestamptz NOT NULL,
    UNIQUE (tenant_id, kind, version, state)
);

-- 子组件（§5.11）：同一 runtime 可挂多个可独立升级的工具
CREATE TABLE runtime_components (
    id            uuid PRIMARY KEY,
    kind          text NOT NULL,          -- 归属：node / python
    name          text NOT NULL,          -- pnpm / npm / corepack / pip / uv
    version       text NOT NULL,
    root_path     text NOT NULL,
    entry_path    text NOT NULL,
    sha256        text NOT NULL,
    size_bytes    bigint NOT NULL,
    installed_at  timestamptz NOT NULL,
    UNIQUE (kind, name, version)
);

-- 环境快照：可复现的单位（runtime + components + 项目锁摘要）
CREATE TABLE environment_manifests (
    id            uuid PRIMARY KEY,
    scope_kind    text NOT NULL,
    scope_id      text NOT NULL,
    manifest      jsonb NOT NULL,          -- §5.11 的结构
    manifest_hash text NOT NULL,           -- 内容哈希，便于判断"环境是否变过"
    created_at    timestamptz NOT NULL,
    UNIQUE (scope_kind, scope_id)
);
```

迁移脚本按现有规矩写到 `migrations/sql/0027_runtime_installs.sql`，并在
`migrations/sql/head.txt` 里更新版本——**Go 侧建库会发现它**（见
[architecture.md](architecture.md) §5）。

## 11. 事件契约

管理面端点见 §5.10。运行时相关的事件（前端据此显示进度与状态）：

| 事件 | 字段 | 时机 |
|---|---|---|
| `runtime_download` | `kind` `version` `phase` `received` `total` | phase: `resolving` / `downloading` / `verifying` / `extracting` / `done` |
| `runtime_bound` | `scope_kind` `scope_id` `kind` `version` | 解析完成、绑定写入后 |
| `runtime_required` | `kind` `constraint` `source` | 执行前发现缺运行时（命令**未执行**） |
| `runtime_broken` | `kind` `version` `reason` | 自检发现损坏 |

`runtime_required` 必须带 `source`（需求来自哪个文件：`.python-version` /
`package.json#engines` / `.chiron/runtimes.json`），否则用户不知道为什么要装这个版本。

## 12. 风险与未决问题

### 风险

1. **体积失控**：JDK 与 Node 都大。缓解：P8-0 先实测；超预算就只提供"最小可用"
   （JDK → JRE 级；Node 去掉 npm 缓存）。
2. **uv 的外网依赖**：`uv python install` 自己去下载。企业内网需要能拦住它并走
   我们发布的 zip——所以 P8-5 必须保留 zip 回落路径。
3. **注入层回归**：`SandboxedEnv` 是安全边界，改错会放宽沙箱。缓解：P8-3 必须
   先写"未绑定 profile 时环境完全一致"的回归测试。
4. **版本下架**：锁文件要求的版本从 Release 消失。缓解：报错并列出可用版本，
   **不静默替换**。
5. **团队模式下文件系统层无法区分应用用户**：多个应用用户共用一个 OS 账户，
   A 与 B 的 `envs/` 在磁盘上互相可读（API 层仍有 workspace 鉴权）。**强隔离需要
   OS 级边界**（每用户/每 workspace 一个进程或容器），那是架构级决定，不在本规划内。
   缓解：env 路径不按"用户"而是按 workspace，且 API 不暴露任何跨 workspace 的 env 操作。
6. **同一 workspace 协作共享 env**：队友同时改依赖会互相影响（这是有意的）。
   缓解：文件锁 + 审计 + `environment_changed` 事件；需要"完全独立"时可给会话开
   `ephemeral env`（影子内临时 venv，不写回 workspace env）。

### 需要拍板的开放项

| 问题 | 选项 | 建议 |
|---|---|---|
| 清单签名 | 只 sha256 / 加 ed25519 签名 | 先 sha256；有内网分发再补签名 |
| 下载源 | GitHub Release / 内网对象存储 | 默认 GitHub，用 `CHIRON_RUNTIME_BASE_URL` 可换 |
| Node/JDK 是否默认下载 | 首次需要时下载 / 仅手动预装 | 首次需要时**确认后**下载（不是静默） |
| `system` 运行时 | 永久禁用 / 允许显式启用 | 允许但默认关，并在 UI 标注"不可复现" |
| arm64 | 现在支持 / 以后 | 以后（当前只交付 x64） |
| 强隔离的边界 | 应用层（现状）/ OS 级（进程或容器隔离） | 先应用层；若团队要求"互相不可读"，再评估 OS 级 |
| 同一 workspace 的依赖变更 | 共享 env + 通知 / 每人独立 env | 共享（符合团队语义），提供 `ephemeral env` 作为逃生口 |
| 机器级只读层的价值确认 | 需要 / 不需要 | **需要**：团队模式已确认，机器级可省多实例与多 OS 账户的重复下载 |

## 13. 与已完成工作的衔接

| 已有的 | 本规划怎么用 |
|---|---|
| `runtimepython.go` 的下载/校验/原子替换 | 直接泛化（P8-1），不重写 |
| `install.go` 的 venv 模型与 `RebindVenvBinding` | Python env 复用它，避免再造一套 venv 逻辑 |
| `runtime-state.json` | 不动；runtime 不需要写进它 |
| `tools.SandboxedEnv` | **不放宽白名单**，只在上层叠加 overlay（P8-3） |
| `internal/isolation` 影子机制 | 只加"需求探测 + 绑定"，不改克隆/配额核心 |
| `release.yml` | 增加附件 job，不动现有 exe 构建 |
