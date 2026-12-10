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

目录布局（`<userData>` 是平台数据目录）：

```
<userData>/
├── runtimes/                        ← 共享、跨工作区复用、不占影子配额
│   ├── index.json                    已安装清单（版本、来源、校验、安装时间）
│   ├── python/
│   │   └── 3.12.9/                   CPython 解包根（含 python.exe）
│   ├── node/
│   │   └── 22.11.0/                  node.exe + npm + npx
│   ├── jdk/
│   │   └── 21.0.5+11/                bin/java.exe + include/ + lib/
│   └── uv/
│       └── 0.5.14/                   uv.exe
├── envs/                            ← 派生的环境（计配额）
│   └── python/<profile-id>/venv/     uv venv 产物（pyvenv.cfg 指向 runtimes/python/<ver>）
└── local/                           现有本地栈（PG / Redis），不动
```

为什么 `runtimes/` 与 `envs/` 分开：runtime 可被多个 venv 共享（一份 CPython 供多个
venv 使用是标准做法），而 venv 是项目级的、会装一堆依赖。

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

### 5.4 存储、配额与回收

- `runtimes/` **不计**影子配额（共享资源）；`envs/` 与工作区的 `node_modules`
  **计入**。
- `runtime_installs` 记录：kind、version、platform、来源 URL、sha256、安装时间、
  最后使用时间、大小。
- 回收策略：`runtimes/` 只在**磁盘紧张**或用户显式清理时回收；
  回收顺序 = 最后使用时间最久且**未被任何 profile 引用**。
- `index.json` 与 DB 双写：DB 是权威（可查询/统计），`index.json` 是**可移植副本**
  （换机/离线导入时可读）。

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
| Node 22 win-x64 | **待实测**（P8-0 填入） | 公开 win-x64 zip 通常几十 MB |
| JDK 21 win-x64 | **待实测**（P8-0 填入） | 通常比 Node 更大 |

**不在文档里猜数字**：P8-0 先实测再回填，超预算就砍（例如 JDK 只提供 JRE 级镜像）。

## 8. 安全

| 面 | 要求 |
|---|---|
| 传输 | 仅 https；`CHIRON_RUNTIME_MIRROR_ALLOWED_HOSTS` 收紧可信主机 |
| 完整性 | sha256 强制校验（不匹配即删）；签名作为加固项 |
| 来源 | 只从 index.json 的 `file` 取，不接受任意 URL 参数 |
| 解包 | 防 zip-slip（拒绝 `..`、绝对路径、符号链接）；限制解包总大小与文件数 |
| 执行 | runtime 目录**只读**使用；npm/pip 全局安装改写到 `envs/` 下 |
| 注入 | overlay 路径必须落在 `runtimes/`、`envs/` 根内（`isPathWithin`） |
| 审计 | 每次下载/导入写一条审计记录（谁、什么时候、哪个版本、校验值） |
| 知情 | 大于 50 MiB 的下载必须先让用户确认（默认） |

## 9. 分阶段计划

| 阶段 | 内容 | 验收 |
|---|---|---|
| **P8-0** 测量与定型 | 实测 Node/JDK 体积；确认上下载源与固定 URL；敲定 index.json 结构 | 预算表填上真实数字；index schema 冻结 |
| **P8-1** 泛化下载器 | `EnsureRuntime` + `Spec` + kind；把 `EnsureRuntimePython` 改为调用它（行为不变） | 原 runtime-python 用例全绿；新增 node/jdk 的 manifest 解析与 zip-slip 用例 |
| **P8-2** 存储与解析 | `runtimes/`、`envs/` 布局；`index.json` 本地副本；DB 表 `runtime_installs`；版本解析 + 锁文件 | 同一需求在两条路径（已装/未装）解析出同一版本；锁文件可复现 |
| **P8-3** 注入层 | `runtimeOverlay`；与 `SandboxedEnv` 合并；`isPathWithin` 校验 | 未绑定 profile 时命令环境与今天完全一致（回归测试）；绑定后 `python --version`/`node -v`/`java -version` 正确 |
| **P8-4** 影子集成 | 需求探测、按需下载事件、`runtime_required` 错误、配额与 TTL 联动 | 新建影子工作区跑 `python -c` 能在未预装时给出可执行提示并下载成功 |
| **P8-5** Python 多环境 | uv 接入；`uv venv` 每 profile；依赖安装走 uv | 两个项目要 3.11 与 3.12 并存互不影响 |
| **P8-6** 发布 | `scripts/runtimes/manifest.yaml`；`release.yml` 附件 job；文档与设置页 | tag 发布后能从 Release 装上 node/jdk/python；离线导入可用 |

顺序理由：P8-1/2 是纯后端、可单测；P8-3 会碰执行路径，风险最高，所以放在有
P8-1/2 的地基之后；P8-4 才接影子；P8-5 的 uv 依赖外网行为，放后面便于单独验证。

## 10. 数据模型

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

-- 绑定（profile）：某个工作区/项目用哪些 runtime
CREATE TABLE runtime_bindings (
    id            uuid PRIMARY KEY,
    scope_kind    text NOT NULL,          -- workspace | project | global
    scope_id      text NOT NULL,
    kind          text NOT NULL,
    version       text NOT NULL,
    created_at    timestamptz NOT NULL,
    UNIQUE (scope_kind, scope_id, kind)
);
```

迁移脚本按现有规矩写到 `migrations/sql/0027_runtime_installs.sql`，并在
`migrations/sql/head.txt` 里更新版本——**Go 侧建库会发现它**（见
[architecture.md](architecture.md) §5）。

## 11. 管理面与遥测

- `/v1/runtimes`：列出已安装（kind/version/大小/最后使用）、可用（index 里但未装）
- `POST /v1/runtimes/{kind}/{version}/install`：触发下载（进度走事件）
- `DELETE /v1/runtimes/{kind}/{version}`：删除（被绑定引用时拒绝，或要求 `force`）
- `POST /v1/runtimes/import`：离线 zip 导入
- 事件：`runtime_download`（phase: resolving/downloading/verifying/extracting/done）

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
5. **多用户共享机器**：`<userData>` 是每用户的，多用户会重复下载。缓解：先按用户
   隔离（简单、安全）；需要共享时再做"机器级 runtime 缓存"（后续）。

### 需要拍板的开放项

| 问题 | 选项 | 建议 |
|---|---|---|
| 清单签名 | 只 sha256 / 加 ed25519 签名 | 先 sha256；有内网分发再补签名 |
| 下载源 | GitHub Release / 内网对象存储 | 默认 GitHub，用 `CHIRON_RUNTIME_BASE_URL` 可换 |
| Node/JDK 是否默认下载 | 首次需要时下载 / 仅手动预装 | 首次需要时**确认后**下载（不是静默） |
| `system` 运行时 | 永久禁用 / 允许显式启用 | 允许但默认关，并在 UI 标注"不可复现" |
| arm64 | 现在支持 / 以后 | 以后（当前只交付 x64） |

## 13. 与已完成工作的衔接

| 已有的 | 本规划怎么用 |
|---|---|
| `runtimepython.go` 的下载/校验/原子替换 | 直接泛化（P8-1），不重写 |
| `install.go` 的 venv 模型与 `RebindVenvBinding` | Python env 复用它，避免再造一套 venv 逻辑 |
| `runtime-state.json` | 不动；runtime 不需要写进它 |
| `tools.SandboxedEnv` | **不放宽白名单**，只在上层叠加 overlay（P8-3） |
| `internal/isolation` 影子机制 | 只加"需求探测 + 绑定"，不改克隆/配额核心 |
| `release.yml` | 增加附件 job，不动现有 exe 构建 |
