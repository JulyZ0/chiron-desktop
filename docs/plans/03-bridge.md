# P3 — 前端桥接

前置：P2 六组全部验收通过。

## 目标

`window.chironDesktop.*` 的调用从 Electron IPC 转到 Wails Service，前端业务源码改动为零。

## 现状

`preload.cjs` 通过 `contextBridge.exposeInMainWorld('chironDesktop', {...})` 暴露约 30 个方法，
方法体统一是 `ipcRenderer.invoke('<channel>', payload)`。反向事件走 `ipcRenderer.on`。

## 方案

不做前端改造。由 Go 侧生成等价对象，注入到 `index.html`（P1 的 1d 注入位）：

```js
window.chironDesktop = Object.assign(config, {
  __invoke: (method, args) => window.wails.invoke('main', method, args),
})
```

每个方法体变成一行转发。channel → Service 方法的映射表**只在 Go 侧维护一份**，
前端注入脚本由该表生成，不手写。

## 任务

1. `internal/shell/bridge/registry.go` — `map[string]string`（channel → Service.Method），单一真源
2. `internal/shell/bridge/inject.go` — 按 registry 生成注入脚本，交由 P1 的 AssetsHandler 拼进 `index.html`
3. 反向事件：`webContents.send` 的等价物用 `application.Events.Emit`；前端订阅点若无法零改动，
   在注入脚本里补一个 `ipcRenderer` 形状的垫层（仅垫层，不动业务代码）
4. 逐组核对：P2 每组的功能项在 Wails 下重跑

## 验收

1. `grep -rn "ipcRenderer\|electron" frontend-vue/src/` 结果为 0
2. `git diff --stat frontend-vue/src/` 为空（或仅垫层相关的一处，需在 PR 说明里单独列出）
3. P2 六组验收项全绿
4. 映射表与实际 Service 方法无悬空项（启动时校验，缺一即失败）

## 回滚

回退 `internal/shell/bridge/` 与注入脚本生成，前端恢复读 `apiUrl` 即可运行在 P1 状态。

---

# 实测

探测对象：本仓库 `go.mod` 锁定的 `github.com/wailsapp/wails/v3 v3.1.0`（模块缓存
`C:\Users\athenavi\go\pkg\mod\github.com\wailsapp\wails\v3@v3.1.0`），CLI 版本
`wails3 v3.1.0`（`C:\Users\athenavi\go\bin\wails3.exe`）。下面每条都给证据，**没有实测
到的部分在第 6 节单独列出，不当作已完成**。

## 1. 页面被注入了什么

**结论**：`/wails/runtime.js` 是 Wails 自己的 asset 中间件在应用 `Assets.Handler` **之前**
拦下的 ES module；它执行时挂两个全局：`window.wails`（运行时命名空间：`Call` /
`Events` / `Window` / `Clipboard` / `Dialogs` / `Stream` / `Updater` …）与
`window._wails`（`invoke` / `clientId` / `dispatchWailsEvent` / `flags`），并回发
`wails:runtime:ready`。**没有 UMD，没有自动插入的 `<script>` 标签**，因此页面必须自己
`import('/wails/runtime.js')`（动态 import 在经典 script 里合法）才能拿到 `window.wails`。

证据：

| 事实 | 位置 |
|---|---|
| `/wails/runtime.js` 在中间件里短路，`next.ServeHTTP` 只处理其它路径 | `pkg/application/application.go:130-160` |
| `window.wails=_o`（命名空间对象）与 `window._wails.invoke/clientId/...` | `internal/assetserver/bundledassets/runtime.js`（`go()` 尾部，offset≈58091） |
| 文件末尾是 `export{Wr as Android,...}` —— 只能按 module 加载 | 同上 |
| 回发 `wails:runtime:ready` | 同上；`pkg/application/webview_window.go:880` 收到后置 `runtimeLoaded` |
| 传输层：`window.chrome.webview.postMessage` | 同上 `x()`：`window.chrome.webview.postMessage.bind(...)` |
| Go 侧还会预置 `window._wails.invoke` | `internal/runtime/runtime_windows.go`（`invoke` 常量） |

对注入脚本的含义：**加载方式是 `import('/wails/runtime.js')`，不能写 `<script src>`**。
另外 `/wails/` 前缀的请求到不了 `configInjector`（`cmd/chiron-desktop/assets.go`），
所以 assets 层不需要为它分流。

## 2. 绑定方法的 JS 调用形式

**结论**：`window.wails.Call.ByName("<pkgPath>.<TypeName>.<MethodName>", ...args)`，
参数是**按位置**展开的 JSON 数组，**不需要生成 bindings 文件**。Go 侧按 `methodName`
在绑定表里精确查找（`Bindings.Get`），并要求**实参个数与 Go 方法形参严格相等**（含
`context.Context` 时由框架补，不用传）。

证据：

- `Call.ByName = wn(e,...t) => Cn({methodName:e, args:t})` —— `runtime.js` 的 `Cn/wn`。
- `pkg/application/messageprocessor_call.go:104-112`：`options.MethodName != ""` 时走
  `bindings.Get(&options)`，查不到返回 `unknown bound method name`。
- `pkg/application/bindings.go:getMethods`：`fqn = pkgPath.Type.Method`；
  `if argCount != len(b.Inputs) → TypeError`。
- 实测生成物（`wails3 generate bindings -names`）里正是这个字符串：
  `$Call.ByName("github.com/JulyZ0/chiron-desktop/internal/shell/api.Probe.Ping")`。

推论（已落进 registry）：`Arity` 必须从 Go 方法签名反射出来，缺参不能靠「少传」，
只能补 `null`（`json.Unmarshal(null, &string)` 是 no-op，不会报错）。

## 3. 事件订阅签名

**结论**：`Events.On(name, cb) → () => void`（返回取消订阅函数）；回调收到的**不是**
裸数据，而是 `{ name, data, sender? }`。另有 `Once` / `Off` / `OffAll` / `Emit`。

证据：`internal/runtime/desktop/@wailsio/runtime/src/events.ts` ——
`export function On(eventName, callback): () => void { return OnMultiple(..., -1) }`；
`dispatchWailsEvent` 构造 `new WailsEvent(name, data)` 后派发；
`window._wails.dispatchWailsEvent = dispatchWailsEvent`。

对注入脚本的含义：`onQuickAskText(cb: (text) => void)` 这类 preload 形状必须在垫层里
取 `ev.data.text`，不能把 `ev` 直接给回调（否则前端拿到的是对象）。

## 4. 生成 bindings 的命令与落点

**结论**：`wails3 generate bindings [-names] [-b] [-ts] -d <OUT> ./cmd/chiron-desktop`。

- scheme 的扫描起点是**主包**（它在主包里找 `application.NewService(...)` 实参）；
  只扫 `./internal/shell/api/...` 会得到 `0 Services`。
- 默认输出目录 `frontend/bindings`（相对 cwd），`-clean` 默认 `true` 且**只清它自己的
  输出目录**；生成过程不读不写任何既有前端文件（`internal/commands/bindings.go`）。
- `-names` 用 `Call.ByName("<FQN>")`，不加（默认）用 `Call.ByID(<fnv 哈希>)`。
- 本仓库实测（`-d` 指向系统临时目录，未落盘到仓库内）：

```
Processed: 257 Packages, 14 Services, 85 Methods, 0 Enums, 69 Models, 0 Events
WARNING [warn] package .../internal/shell/webview: function types are not supported by encoding/json
```

14 个服务 = `api.Probe` + 六组（secure 5、ops 4、其余各 1）。`webview` 的告警来自
`BrowserOps` 返回带 `func` 字段的结构体（它不是通道目标，不影响本阶段）。

**落点建议**：本阶段不生成 bindings 文件 —— 注入脚本直接用 `Call.ByName`，FQN 由 Go 侧
反射算出（与生成器逐字一致，`TestFQNMatchesWailsBindingNames` 钉住）。若将来要用生成物，
`-d frontend-vue/src/bindings`，并且要装 `@wailsio/runtime` 或用 `-b` 走内嵌运行时。

## 5. 交付物与覆盖度

```
internal/shell/bridge/
├── registry.go        通道表 → 绑定方法的解析与校验（Resolve / New / Registry）
├── entries.go         69 条通道的唯一真源（顺序同 inventory-ipc.md #1-#69）
├── inject.go          注入脚本生成（Config / Script / Snippet）
├── env.go             启动常量的环境变量入口
├── registry_test.go   规模、悬空、组台账漂移、漏接、未注册、FQN 拼法、preload 对照
├── inject_test.go     脚本形状断言 + node 真实执行
└── node_harness_test.go  node 侧的 window.wails 桩与 32 条断言
```

**覆盖**：

| 项 | 数量 | 说明 |
|---|---|---|
| 通道 | **69 / 69** | 62 invoke + 7 event |
| preload 方法 | **68 / 69** | `preload.cjs` 65 个方法覆盖 65 条通道；`quick-ask-preload.cjs` 3 个方法覆盖另外 3 条 |
| 无 preload 面的通道 | 1 | `desktop:reset-two-factor`（inventory 异常 A1，源码里从未被 preload 暴露）；registry 仍给它一条 `resetTwoFactor()` |
| 由组 `ChannelMap()` 派生 | **35** | 2a 22 + 2d 7 + 2e 6；bridge 只写 JS 方法面，方法与服务从组台账反查并双向核对 |
| 在 bridge 显式声明 | **34** | 2b 10 + 2c 15 + 2f 9 —— 这三组没有导出 `ChannelMap()` |
| 悬空校验 | 启动时 | `bridge.New(services)` 返回 error 即失败（`cmd/chiron-desktop` 接线时用） |

`registry` 与 `preload.cjs` 的对照是测试自动跑的（`TestPreloadSurfaceCovered`），
`frontend-vue/electron/` 在 P5 删除后该用例自动 skip。

**入参整形只有 4 条**需要手写等价实现（其余 58 条 invoke 都是按 Go 形参个数原样透传）：
`setGlobalShortcut`（`{binding}`）、`setTrayUnread`（`{count}`，负数归零）、
`verifyLockPassword`（字符串或对象 → `{password,token}`）、`quickAsk.submit`（`{text}`）。
参数个数一律按 `Arity` 给满，`undefined` 折成 `null`。

**事件 7 条**：事件名与通道名逐字相同；`window-state`/`runtime-stage`/`engine-crash` 直接
给 `ev.data`，`auto-lock` 给 `ev.data || {}`，`quick-ask`/`quick-ask-reset` 不带参数，
`quick-ask-text` 取 `data.text` 且空串不回调（对齐 `preload.cjs:73-81`）。

**接线方式**（`cmd/chiron-desktop/**` 归聚合入口，本阶段未改）：

```go
// assets.go: newAssetHandler() 里，与 P1 的配置脚本同一处注入点、拼在它之后
registry, err := bridge.New(nil)          // nil = 只校验绑定表；传 services 可加校验注册面
if err != nil { return nil, err }
snippet, err := registry.Snippet(bridge.Config{})  // 零值 = 按运行环境取默认
// 然后在 inject() 里把 snippet 追加到 `<script>window.chironDesktop = ...;</script>` 之后
```

`Config` 的零值来源：`Platform`（`runtime.GOOS` → `win32`/`darwin`/`linux`）、
`TitleBar`（`--chiron-titlebar=` → `CHIRON_TITLEBAR` → 兜底 `custom`）、`DeviceToken`
（`CHIRON_DEVICE_TOKEN`）、`AllowInsecure`（`CHIRON_DESKTOP_ALLOW_INSECURE`）。
`apiUrl` / `mode` / `version` 不在这里重复注入，仍由 P1 的 `assets.go` 给。

## 6. 验收与未实测

| 验收项 | 结果 |
|---|---|
| `go build ./...` | exit 0 |
| `go vet ./...` | exit 0 |
| `go test ./internal/shell/bridge/` | 15 个用例全过（含 node 真实执行 32 条断言） |
| `go test ./internal/shell/... ./cmd/chiron-desktop` | 全绿 |
| 一个方法真的跑通 | **半程**：见下 |

「跑通」目前拿到的是两段证据，**不是在真窗口里**：

1. JS 段（真执行）：`TestScriptRunsInNode` 把生成的脚本文本交给 node，用
   `window.wails` 桩接住 `Call.ByName` / `Events.On`，断言 32 条：FQN 字符串、位置参数
   个数、4 条入参整形、7 条事件的载荷整形与取消订阅。脚本能被解析、能装配、能发调用。
2. Go 段（真表）：`TestProbePingResolves` 用注册表同一条解析路径算出
   `...api.Probe.Ping`，与 `wails3 generate bindings -names` 的产物逐字相同，再反射调用
   拿到 `pong`；`TestFQNMatchesWailsBindingNames` 用 4 条通道钉住 FQN 拼法。

**没做到的一段**：从 WebView2 页面里发起一次真实 `Call.ByName` 并看到 `pong` 返回。
卡点具体是：本会话里起窗口只能看到「窗口开了」，读不到页面控制台；而能读页面的
CDP 需要 `AdditionalBrowserArgs: ["--remote-debugging-port=0"]`，它只能写在
`cmd/chiron-desktop/main.go` 的 `application.Options` 里（见 `gaps.md` 的 CDP 段），
本阶段不可写。补这一步的最小改动（归聚合入口）：

```go
// main.go 的 Options 里加一行，或用 ExecJS 冒烟：
// opts.Windows.AdditionalBrowserArgs = []string{"--remote-debugging-port=0"}
// 或 window.Service 启动后：win.ExecJS(`window.chironDesktop.getAppInfo().then(v => console.log(v))`)
```

## 7. 已知差异（都是显式接受，不是遗漏）

| # | 差异 | 原因 | 影响 |
|---|---|---|---|
| B1 | 有 `(T, error)` 返回值的方法在出错时 JS 是 **reject** 而不是 RESOLVE 一个值 | Wails 的 `BoundMethod.Call` 把 error 变成调用失败（`bindings.go`） | `titleBar.toggleMaximize` / `getState` / `setMode` / `testApiUrl` / `setApiUrl` / `getToken` / `getDeviceId` 在**出错分支**上前端会拿到异常。前端这些调用点本来就在 `try/catch` 或 `.catch` 里（`device.ts`），错误语义更接近 Electron 的 invoke 抛错 |
| B2 | `versions.electron` / `versions.chrome` 恒为空串 | WebView2 没有 Electron/Chromium 版本号 | 与 `window.Service.AppInfo` 的空值一致；前端没有读它 |
| B3 | `deviceToken` 只在启动时按环境变量注入，拿不到磁盘里的 token | token 由 2c 的 `TokenService` 持有，注入发生在 `assets.go`（服务之前） | `api/index.ts:61` 落到 `localBearerToken`；`loadDesktopToken()` 仍走 `getToken()` 绑定方法，最终值正确，只是多一次调用 |
| B4 | `titleBar.mode` 的解析镜像了 `window.resolveTitleBarMode` 的主窗口分支 | 该函数未导出 | 目标值其实由 `window.MainWindowOptions().Frameless` 决定；两处不一致时视觉上会多画/少画一层自绘标题栏（`AppLayout.vue:65`） |
| B5 | macOS 的 `inset` 与 `custom` 在垫层里不可区分 | 只镜像 env/argv，不看窗口实现 | 仅 darwin 且显式 `inset` 时降级成 `custom`；本阶段只有 Windows |
| B6 | `notifyNative` 不再在「标题与正文都为空」时跳过 IPC 发送 | preload 的前端侧判断挪到了 Go 的 `NotifyNative`（空正文直接返回） | 行为等价 |
| B7 | `quickAsk` 挂在 `window.chironDesktop.quickAsk`，同时别名到 `window.quickAsk` | 原实现是两个独立全局 | 两个名字都能用；该页资源还没进 dist（gaps D3），暂时只是预留 |

## 8. 带回给其它阶段

1. **2b/2c/2f 建议补 `ChannelMap()`**（与 2a/2d/2e 同形的 4 字段结构）。本阶段的
   34 条通道之所以要在 `entries.go` 里重写一遍通道名，就是因为那三组没有导出对照表；
   有了它，registry 的「反向检查：组里有、bridge 没接」才能覆盖全部 69 条。
2. **2c 可以导出 `autoLockEventName`** 或给 `AutoLockEvent()` 访问器，这样
   `eventProblems()` 就能像 `stack.RuntimeStageEvent` 一样把事件名也核上。
3. **P1 的 `assets.go` 需要一处拼接**（第 5 节的 4 行）。`__CHIRON_DESKTOP_CONFIG__`
   占位符在当前的 `frontend-vue/index.html` 里不存在，注入走的是「插在 `</head>` 前」
   分支，所以 bridge 片段必须和配置片段一起、排在它后面。
4. **P4/P5**：`gaps.md` 里 D1（`setup.html`）与 D3（quick-ask 页）补资源后，本垫层的
   `openSetup` / `quickAsk.*` 不用再改。

