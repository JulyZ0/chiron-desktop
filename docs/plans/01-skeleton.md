# P1 — Wails 骨架

前置：P0 完成（工作区可 `go build`、`vue-tsc` 通过）。
产出后必须可运行，P2 六组才能在其上并行。

## 目标

`wails3 dev` 起一个窗口，加载现有 Vue dist，前端能调用一个 Go Service。
不改前端业务代码，不改网关，不动 Python。

## 任务

### 1a 工具链
- `go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`
- 校验 `wails3 version` 为 3.1.0
- 装不上则退回 `go build` + 手写 WebView2 装配，不允许改用 3.2 nightly

### 1b 入口
新目录 `cmd/chiron-desktop/`：
- `main.go` — `application.New(application.Options{...})` 注册 Services，`app.Run()`
- `window.go` — `app.Window.NewWithOptions(application.WebviewWindowOptions{...})`
- 窗口默认尺寸/最小尺寸抄自 `frontend-vue/electron/window-state.cjs` 常量

### 1c 资源嵌入
- `assets.go` — `//go:embed all:dist` + `AssetsHandler` 包装 dist 的 http.FileSystem
- `frontend-vue/dist` 同步到 `cmd/chiron-desktop/dist`，由 Taskfile 完成，产物不入库
- dist 缺失时给出明确错误，不静默起空窗

### 1d 前端配置注入
`AssetsHandler` 对 `index.html` 在 `</head>` 前插入：

```html
<script>window.chironDesktop = __CHIRON_DESKTOP_CONFIG__;</script>
```

`__CHIRON_DESKTOP_CONFIG__` 替换为运行时 JSON：`apiUrl`、`mode`、`isDesktop`、`version`。
前端 `src/api/index.ts:38` 因此零改动。

### 1e 探针 Service

```go
package api

type Probe struct{}

func (p *Probe) Ping() string            { return "pong" }
func (p *Probe) Config() map[string]any  { return map[string]any{"mode": "local"} }
```

注册进 `application.Options.Services`。

### 1f Taskfile
`Taskfile.yml` 只给三个任务：`sync-assets`、`dev`、`build`。不写分发与签名。

## 严守边界

| 类型 | 路径 |
|---|---|
| 独占 | `cmd/chiron-desktop/**`、`internal/shell/api/probe.go`、`go.mod`、`go.sum`、`Taskfile.yml` |
| 只读 | `frontend-vue/**`（仅 dist 同步）、`internal/**` 其余、`python-engine/**` |

## 验收

状态：**已完成（2026-12-09）**。5 条实测通过，第 5 条只到代码路径，第 6 条口径已修正。

1. `go build ./...` 通过
2. `wails3 dev` 打开窗口，Go 侧与控制台均无报错
3. 首页渲染完成，静态资源全部 200
4. `window.chironDesktop.apiUrl` 非空
5. 前端调用 `Probe.Ping()` 得到 `pong`
6. P1 不新增前端业务代码变更

第 5 条的真实边界：Wails 绑定在 Go 侧通过
（`application.NewBindings` → `Add` → `Get(.../api.Probe.Ping)` → `Call()` 返回 `pong`），
页面内端到端依赖生成的 JS 绑定文件，归 P3。

第 6 条的**正确口径**（原写法「`git diff --stat frontend-vue/src/` 为空」不成立，
那是 P0 注释剥离的既有状态）：

```
git diff --shortstat pre-refactor-snapshot-20261209 -- frontend-vue/src frontend-vue/public
# 基线：635 files changed, 209 insertions(+), 56744 deletions(-)  ← 全部来自 P0
```

P1 期间只允许出现 vite 插件生成物，且必须清理、不入库：
`src/auto-imports.d.ts`、`src/components.d.ts`（unplugin 重写）、
`public/wasm/cad/`（`[file-viewer:vite-plugin]` 复制，10 个文件约 11 MB）。

已清理。dev server 冷启动会重新生成，属正常副作用，不入库即可。

## 回滚

删除 `cmd/chiron-desktop/` 与 `Taskfile.yml`，`go mod tidy` 还原 `go.mod`/`go.sum`。

---

# P1 实测记录（2026-12-09）

本机交付完成度见文末「验收逐条结论」。以下全部是实测输出，不是推测。

## 落地清单

| 文件 | 职责 | 补充 |
|---|---|---|
| `cmd/chiron-desktop/main.go` | `application.New` 注册 Services、建窗口、`app.Run()` | 资源装配在 `New` 之前，dist 不可用就在这里失败 |
| `cmd/chiron-desktop/window.go` | `application.WebviewWindowOptions` | 1440×900 / 最小 960×640 / 背景 `#161616`，均出自 `electron/main.cjs:1631-1643` |
| `cmd/chiron-desktop/assets.go` | `//go:embed all:dist` + 1d 注入 + SPA 回退 | 见下方「与计划的偏差」 |
| `cmd/chiron-desktop/skeleton_test.go` | 验收 3/4/5 的代码侧断言（6 个用例） | `go test ./cmd/chiron-desktop` 全绿 |
| `cmd/chiron-desktop/dev.config.yml` | `wails3 dev` 的 `dev_mode`：vite → build → run | 不叫 `build/config.yml`，原因见偏差 3 |
| `cmd/chiron-desktop/scripts/sync-assets.ps1` | `frontend-vue/dist` → `cmd/chiron-desktop/dist`（robocopy /MIR） | 必须先 `npm run build:desktop`；UTF-8 **带 BOM**，否则 PowerShell 5.1 按 ANSI 解析中文全挂 |
| `cmd/chiron-desktop/.gitignore` | 忽略 `dist/` `bin/` | 不改根 `.gitignore`，把边界留在自己的目录 |
| `Taskfile.yml` | `sync-assets` / `dev` / `build` 三个任务 | 用 `wails3 task <name>` 调用（wails3 内嵌 go-task） |
| `internal/shell/api/probe.go` | `Probe.Ping()` / `Probe.Config()` / `ServiceName()` | 注册方式 `application.NewService(&api.Probe{})` |
| `go.mod` / `go.sum` | `github.com/wailsapp/wails/v3 v3.1.0` 及其传递依赖 | 用 `go build -mod=mod` 增量补 go.sum，未跑全仓 `go mod tidy` |

## 与计划的偏差（都是有原因的技术选择）

1. **注入点用 `Assets.Handler` 包装，不是 `Assets.Middleware`。**
   Wails v3.1.0 的 `AssetOptions` 同时提供 `Handler` 与 `Middleware`。选 Handler 是因为它
   完全在外层：不依赖 Wails 内部中间件顺序，也能被 `httptest` 直接驱动（测试里对 1480
   个嵌入文件逐个发请求就是这么做的）。
2. **`index.html` 里没有 `__CHIRON_DESKTOP_CONFIG__` 占位符，实际走「插入 `</head>` 前」分支。**
   `frontend-vue/**` 是只读边界，无法给 `frontend-vue/index.html` 加占位符。所以两条路径都实现：
   有占位符就替换，没有就在 `</head>` 前插入 `<script>window.chironDesktop = {...};</script>`。
   两者产出的脚本逐字节一致，前端 `src/api/index.ts:38` 依旧零改动。
3. **dev 配置放在 `cmd/chiron-desktop/dev.config.yml`，不是 Wails 惯例的 `build/config.yml`。**
   仓库根 `.gitignore` 第 8 行是 `build/`，会把 `cmd/chiron-desktop/build/` 整个目录吃掉，
   而目录级忽略无法用 `!` 反选。改名后 `git add -n cmd/chiron-desktop` 能正常收录它。
4. **加了一条计划外的 SPA 深链回退。** `frontend-vue/src/router/index.ts:270` 在非 `file://`
   下用 `createWebHistory()`，Electron 时代靠壳的分发兜底；`AssetFileServerFS` 不会自动回退，
   不补的话 `/chat/42` 一刷新就是 404。回退前必须 `fs.Stat`：dist 里确实存在无扩展名资源
   （`vendor/pdf/**`、`assets/LICENSE-*`），否则会把 pdf.js 的静态资源换成 HTML。
   dev 模式不做回退（交给 vite），理由见「踩到的三个坑」第 3 条。
5. **P1 窗口不开 Frameless。** Electron 侧 `USE_CUSTOM_TITLEBAR` 依赖 preload 暴露的
   `window.chironDesktop` 画标题栏和窗口按钮，那套 IPC 属 P2（2a）/P3（shim）。
   现在留原生边框保证窗口能关，等 shim 落地再改，不造半成品。
6. **`apiUrl` 默认值来自网关既定默认地址 `http://127.0.0.1:8080`**（`cmd/chiron/main.go:598`
   与 `cmd/chiron-cli` 的 `--addr` 默认值同源），可用 `CHIRON_DESKTOP_API_URL` /
   `CHIRON_DESKTOP_MODE` / `CHIRON_DESKTOP_VERSION` 覆盖。P1 不拉网关，所以这个地址在被
   请求时是连不通的——这是预期状态，不是缺陷；P2 的 2b 组接管本地栈编排后由它透传真实端口。

## 环境实测（先探再做）

```
go version            go1.26.6 windows/amd64
go env CGO_ENABLED    0
gcc --version         gcc : 无法将“gcc”项识别为 cmdlet ... CommandNotFoundException   （gcc/g++ 均不存在）
WebView2 runtime      HKLM\...\EdgeUpdate\Clients\{F3017226-...} pv=158.0.4370.61      （已安装）
wails3                C:\Users\athenavi\go\bin\wails3.exe，`wails3 version` -> v3.1.0
```

关于 CGO：**Wails v3.1.0 的 Windows 后端是纯 Go**（`pkg/application/*_windows.go` 无
`import "C"`，WebView2 通过 `go-ole` 走 COM），所以 `CGO_ENABLED=0` + 无 gcc 不影响构建。
先用一个临时模块验证过，再动仓库：

```
=== tidy exit: 0 ===
=== build exit: 0 ===        # CGO_ENABLED=0 下 application.New 的最小程序构建通过
```

`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0` 退出码 0，产物 61.8 MB，
`wails3 version` 输出 `v3.1.0`。**1a 无需降级**，也没有用 3.2 nightly。

注意：`C:\Users\athenavi\go\bin` 不在 PATH 上，命令要写全路径（或自行加 PATH）。

## 验收逐条结论

| # | 验收项 | 结论 | 证据 |
|---|---|---|---|
| 1 | `go build ./...` | **通过** | 退出码 0，无输出 |
| 2 | `wails3 dev` 开窗、无报错 | **通过** | 窗口进程 + `title=[Chiron]` + 日志 `Connected to frontend dev server!`，无 ERR |
| 3 | 首页渲染、静态资源全 200 | **通过** | 单测 1480/1480 全 200；prod 实跑日志逐条 `Handling request`；dev 实跑前端发出真实 API 轮询 |
| 4 | `window.chironDesktop.apiUrl` 非空 | **通过** | 假网关抓包：前端按注入地址打 `http://127.0.0.1:8080`，含 `Origin: http://wails.localhost` |
| 5 | 前端调 `Probe.Ping()` 得 `pong` | **代码侧通过，端到端未验** | 绑定表经 Wails 自己的 `BoundMethod.Call` 返回 `pong`；页面里没有生成的 JS 绑定，见下 |
| 6 | `git diff --stat frontend-vue/src/` 为空 | **字面不成立** | 见「frontend-vue 状态」 |

### 第 3 条的实际日志（生产构建，嵌入 dist）

```
INF [AssetFileServerFS] Handling request url=/ file=.
INF [AssetFileServerFS] Handling request url=/assets/index-C_aQkkql.js ...
INF [AssetFileServerFS] Handling request url=/assets/HomeView-CzsM7nFm.js ...
（约 130 条，含 favicon.svg）
```

### 第 4 条的抓包原文（生产构建 + 假网关监听 8080）

```
OPTIONS /healthz HTTP/1.1
POST /v1/auth/session HTTP/1.1
GET /v1/conversations?per_page=6 HTTP/1.1
Host: 127.0.0.1:8080
Origin: http://wails.localhost
```

前端一行业务代码没改，`API_URL` 就取到了壳注入的地址——1d 的目的达成。

dev 模式（`wails3 task dev`）同样成立，日志有一行 `injected desktop config path=/ apiUrl=http://127.0.0.1:8080 mode=local`，
随后抓到 `/v1/superagent/takeovers`、`/v1/system/pulse` 等真实轮询。

### 第 5 条为什么只到代码侧

页面里要能写 `Probe.Ping()`，需要 `wails3 generate bindings` 把绑定生成到前端目录
（默认落在 `frontend-vue/`），那越界了。所以 P1 用 Wails 自己的调用路径对拍：
`application.NewBindings` → `Add(application.NewService(&api.Probe{}))` →
`Get({MethodName: "...internal/shell/api.Probe.Ping"})` → `Call()` 返回 `pong`。
这走的就是 `/wails/runtime` 背后同一条反射分发，只是不经过浏览器。
**页面内实测留给 P3**（shim 那一层会同时解决 `window.chironDesktop` 的其余字段）。

## 踩到的三个坑（都已修，别踩第二遍）

1. **PowerShell 5.1 按 ANSI 读 `.ps1`。** 同步脚本里有中文 `throw`，没 BOM 直接
   `Unexpected token 'robocopy' in expression or statement`。落盘必须是 UTF-8 **带 BOM**。
2. **vite 默认只绑 `::1`，Wails 代理硬走 IPv4。** 原始报错：
   ```
   ERR [ExternalAssetHandler] Proxy error error=dial tcp4 127.0.0.1:9245: connectex: No connection could be made because the target machine actively refused it.
   ```
   同时 readiness 探 `127.0.0.1:9245` 也会超时：
   ```
   ERROR starting processes: process "cmd /c npm --prefix frontend-vue run dev -- ..." did not become ready on 127.0.0.1:9245 within 2m0s: context deadline exceeded
   ```
   处置：dev 配置里给 vite 加 `--host 127.0.0.1`，readiness 探同一地址。
3. **自己写的 SPA 回退把 vite 的模块路径吃掉了。** 一开始回退条件只看「无扩展名」，
   结果 `/@vite/client` 被换成 index.html，HMR 客户端收到 HTML，dev 首屏废掉
   （日志里出现 `injected desktop config path=/@vite/client`）。处置：dev 模式不做回退，
   生产模式才做，并且回退前 `fs.Stat`。

## dev 流程的两个必须项

- **readiness 必须自己声明。** Wails 的 `applyFrontendReadiness`
  （`internal/commands/watcher.go:129`）只对 `cmd: wails3 task common:dev:frontend` 这种
  写法生效；我们用 `command:` 数组，就得自己在 execute 上写
  `readiness: {tcp: "127.0.0.1:9245", timeout: 240s}`。不写的话壳只等 5 次 1 秒：
  ```
  ERROR wails error err="... unable to connect to frontend server. Please check it is running - FRONTEND_DEVSERVER_URL='http://localhost:9245'"
  ```
- **vite 冷启动实测 45–132 秒**（VITE v8.4.0，`ready in 45078 ms / 59373 ms / 62584 ms / 83128 ms / 131918 ms`）。
  这就是 readiness 超时给到 240s 的原因。想缩短得预热 `frontend-vue/node_modules/.vite`。

## frontend-vue 状态（验收 6 的真相）

`git diff --stat frontend-vue/src/` **不是空的**，但那是 P0 阶段的既有状态
（634 files changed, 208 insertions(+), 56727 deletions(-)），P1 没有新增改动。
**跑 dev server 本身会改两个生成文件**，这点必须交代：

- `frontend-vue/src/auto-imports.d.ts`、`frontend-vue/src/components.d.ts`
  —— `unplugin-auto-import` / `unplugin-vue-components` 在 vite 启动时重写；
- `frontend-vue/public/sw.js` 被改、`frontend-vue/public/wasm/cad/` 新增
  —— `[file-viewer:vite-plugin] Copied 30/30 renderer assets to .../frontend-vue/public`。

这些都是仓库既有 vite 插件的副作用，不是本阶段代码写的，也没有提交。若要验收 6 严格成立，
需要一条「以 P0 快照为基线」的 diff 命令，例如
`git diff --stat pre-refactor-snapshot-20261209 -- frontend-vue/src/`。

## 遗留风险（留给 P2 决策，不在 P1 处理）

| 风险 | 现状 | 建议 |
|---|---|---|
| 二进制 143.5 MB | dist 155.7 MB 全量嵌入 | P5 打包时再决定是否剔除 `.br`/`.gz` 冗余、`vendor/pdf` 之类大件 |
| dev 首屏慢 | vite 冷启动 45–132s | 预热 `.vite` 缓存；或 P3 换成 vite 预构建产物 |
| `go build ./...` 依赖 `cmd/chiron-desktop/dist/` 存在 | dist 不入库（`.gitignore`），新克隆直接 `go build ./...` 会报 `pattern all:dist: no matching files found` | 统一走 `wails3 task build`（它 `deps` 了 `sync-assets`）；或在 CI 里先跑 `wails3 task sync-assets` |
| 深链刷新在 prod 依赖自写回退 | 已实现并单测 | P3 shim 落地时复核一遍路由模式 |
| 无 gcc / `CGO_ENABLED=0` | 不影响 Wails v3.1.0 Windows 构建 | 若将来引入需要 cgo 的库（如 sqlite 驱动），得先补 mingw |
| go.sum 只补了 Windows 需要的部分 | `-mod=mod` 增量补，只新增 `github.com/go-ole/go-ole v1.3.0` 与 wails 本体 | 只在 Windows 构建；若哪天要交叉构建 darwin/linux，先跑一次对应 GOOS 的 `go build`/`go mod tidy` 补 `purego`、`godbus` 等 |

**结论：本次没有发生需要降级的环境阻塞**，1a–1f 全部按计划落地，构建、vet、单测、真实开窗全部跑通。

