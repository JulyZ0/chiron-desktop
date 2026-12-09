# 能力缺口与降级台账

P2 期间实测出的「无法等价」项。每条都在 P5 收尾前必须关闭：或补齐、或产品明确接受。
不允许散落在各组的回复里。

## A. Wails v3.1.0 无等价物（4 条，来自 `inventory-ipc.md` §4）

| 编号 | 能力 | 原实现位置 | 归属 | 状态 |
|---|---|---|---|---|
| G5 | `WebContentsView` 子视图 | `browser-view.cjs:122,163,166,192` | 2e | **已定论**：API 无等价物，改用 Win32 重挂实现，像素级验证通过（见下） |
| G6 | 对非本窗口 webview 执行 JS | `browser-view.cjs:224` + `device-browser.cjs` 7 处 | 2e | **已定论**：可实现，但需哨兵握手 + 结果回送通道（见下） |
| G8 | session partition + `webRequest` 拦截 | `main.cjs:1211,1217,1231` | 2a | **已定论（2e 探测）**：不可实现，只保留策略存储与导航层降级执法（见下） |
| G11 | `senderFrame` 身份 + 逐窗口能力表 | `ipc-guard.cjs` | 2a | **已关闭**（见下） |
| G12 | `shell.openPath` / `showItemInFolder` | `open-path-guard.cjs` / `main.cjs` | 2d | **已用替代实现关闭**（见下） |

### G5 结论（2e 实测）：API 无等价物；用 Win32 重挂达成等价，已像素级验证

**Wails v3.1.0 侧事实（读源码 + 探测）**

- `pkg/application` 只有 `CreateWindowEx` 建顶层窗口（`webview_window_windows.go:588`），
  全文件没有 `WS_CHILD` 分支、没有 `SetParent`、没有 `AddChildView` 之类的子视图入口。
  `WindowManager` 只能 `NewWithOptions/GetByName/Get`，没有「挂进另一个窗口」的 API。
- `WebviewWindow.NativeWindow() unsafe.Pointer` 是公开的，`pkg/w32` 提供 `GetWindowRect/
  SetWindowLongPtr/MoveWindow/ClientToScreen` —— 这就是替代路径的全部原料。

**替代路径与裁决**

| 路径 | 结论 | 理由 |
|---|---|---|
| 独立顶层窗口浮在主窗口上 | 否决 | 不裁剪、不随主窗移动、会盖到别的应用上，语义不等价 |
| 主窗口内 `iframe` | 否决 | 要改 `frontend-vue/**`（本阶段禁改），且跨域 iframe 无法注入高亮/设备操作脚本 |
| WebView2 `ICoreWebView2CompositionController` 手工合成 | 否决 | 需要 `internal/webview2/pkg/edge`，是 wails 模块的 `internal/` 包，外部模块无法 import |
| **Win32 重挂：`SetParent` + `WS_CHILD` + `MoveWindow`** | **采用，验证通过** | 见下 |

**验证证据**（`go run ./internal/shell/webview/_probe`，以及 `_probe/e2e` 跑生产代码路径）

1. 重挂后远端页面真的画在主窗口客户区里、被主窗口边界裁剪
   （`_probe/e2e/e2e_embedded.png`：白色主窗口 + 绿色远端页嵌在指定矩形处）。
2. 主窗口自身渲染不受影响（两页同时可见）。
3. 随主窗口移动：父窗移动 `(-275,+31)`，子窗 `GetWindowRect` 同步 `(-275,+31)`。
4. `Hide()/Show()` 对子窗口有效（`BrowserViewSetVisible` 的底层）。
5. 重挂之后 `ExecJS` 仍然可用（`innerWidth` 随子窗口尺寸变化：400×300 物理 → 267×200 CSS，DPI 150%）。
6. 生产路径端到端 15 项断言全过：`attach → navigate → read → click → get_state → highlight →
   setVisible → setBounds → detach`（`_probe/e2e/main.go`，退出码 0）。

**残留边界（不是缺陷，但要知道）**

- 依赖「一窗一 webview + 顶层窗口假设」这一 Wails 内部不变量；Wails 若改动窗口创建方式（例如
  改用 composition hosting），重挂需要重新验证。已实测 `WebView2CompositionHosting=false` 下有效。
- 未验证：高 DPI 混合显示器拖拽、全屏切换、隔代 focus 链。P3 起真实界面跑起来后应复验。
- `browserView.status` 的 `webContentsId` 换成 Wails 窗口 id（G7 的降级，前端只做展示）。
- `currentUrl()` 拿不到页面自发的跳转（Wails 无 `webContents.getURL()`），返回「最后一次成功导航的地址」。

### G6 结论（2e 实测）：可实现，但有两个前提，缺一即静默失效

**两个坑（都已实测复现并绕过）**

1. `ExecJS` 在 `w.runtimeLoaded == false` 时只是把 JS 塞进 `pendingJS`（`webview_window.go:701-713`），
   **永远不执行也不报错**；而 `runtimeLoaded` 只在页面回发 `wails:runtime:ready` 时置位
   （`webview_window.go:884`），只有加载我方 asset 服务的页面才会回发。远端页面的浏览器视图
   因此会永远等不到它 —— 实测反证：未握手的窗口 ExecJS 无任何反应。
   绕过：视图窗口先用「哨兵页」打开（`NavigateToString` 的 HTML 里回发 `wails:runtime:ready`
   + 一张打点 `img`），握手后再 `SetURL(远端地址)`，标记保持为真。
2. `ExecJS` 无返回值（签名 `func (w *WebviewWindow) ExecJS(js string)`），Electron 的 7 处
   `executeJavaScript` 语义要靠外部通道补。实测两条都可用：
   - `fetch(http://127.0.0.1:PORT/re, {mode:'no-cors'})` —— 不需要 CORS 头与预检；
   - `window.chrome.webview.postMessage(...)` → `application.Options.RawMessageHandler`
     （带窗口身份与 origin，与页面 origin 无关）。

**因此 `device-browser.cjs` 的 op 全部落地**（`navigate/click/type/read/get_state/scroll`），
端到端实测 `read` 从远端页取回 `"E2E TARGET"`、`highlight` 回 `{found:true,painted:'element'}`。

**仍然做不到的**

- `screenshot`：原实现是 `wc.capturePage().toPNG()`，Wails v3.1.0 没有页面截图 API →
  明确返回「不支持，请走 CDP target」，不做假实现。
- `wc.getTitle()` 没有等价属性 → 每次 op 多一次 `Eval("document.title")`（功能等价，代价一次往返）。

**需要一次接线（不接也能跑，只是少一条更稳的通道）**

- `application.Options.RawMessageHandler` 只能由 `cmd/chiron-desktop/main.go` 装（Wails 没有运行期
  setter）。已备好 `webview.WireOptions(&opts)`，加了之后 JS 结果多一条与 origin 无关的回送通道。
- `CHIRON_BROWSER_*` 三个环境变量要给 python 引擎（`browserEngineEnv()` 的等价物）。已备好
  `webview.EngineEnv()`，需要 2b 的引擎环境组装处调用。

### G8 结论（2e 探测）：不可实现，且没有等价替代

- **分区会话**：`chromium.DataPath = globalApplication.options.Windows.WebviewUserDataPath`
  （`webview_window_windows.go:2607`）是**应用级单一目录**，所有窗口共用一个 WebView2 profile。
  实测两个窗口共享 Cookie（同一 origin 下 `document.cookie` 互见）。
  → 浏览器视图与主窗口共用 cookie/存储，「隔离」这层语义消失；这是安全问题，不是文案问题。
- **请求拦截**：`chromium.WebResourceRequestedCallback` 是 internal 回调，且 `processRequest`
  只处理 `wails.localhost`（`webview_window_windows.go:2530-2545`），其余一律放行；没有公开钩子。
  `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS` 这条后门被 `preventEnvAndRegistryOverrides()`
  显式清空（`internal/webview2/webviewloader/env_create.go:169`）。
- **降级处置（已实现）**：`network-policy=offline` 的策略仍会存下来（与 `main.cjs:528` 的闭包
  变量等价，attach 后补下发），执法点退到**顶层导航**：`BrowserOps.navigate` 调
  `ShouldAllowNetworkRequest`，非本地地址直接拒。子资源请求拦不住。
- **CSP 注入 / ACAO 改写**：原实现在 `onHeadersReceived`（`main.cjs:1217-1229`）。无等价物；
  只能在 asset middleware 里覆盖我方 origin，与浏览器视图的远端页面无关。归 2a/2f 决定是否补。
- **权限处理器**：`WebviewWindowOptions.Permissions` / `Windows.Permissions` 是公开的**按窗口静态
  映射**（`webview_window_options.go`），能覆盖 `setPermissionRequestHandler` 的常见形态，但
  没有「按 requestingUrl 判定」与运行期变更 —— 比原实现弱，比没有好。


### CDP 附加能力（2e 顺手做实）

`AdditionalBrowserArgs: ["--remote-debugging-port=0"]` → `<UDF>\EBWebView\DevToolsActivePort` →
`/json/list` 能列出 target。该参数**只能写在 main.go 的 Options 里**。
坑：`%APPDATA%\<app>\DevToolsActivePort` 可能残留旧进程的端口号，需 `/json/version` 探活后才采信。


### G11 关闭依据（2a 实测）

1. Wails 的 bindings 分发在 `messageprocessor_call.go`，只按方法名反射调用，`ServiceOptions`
   只有 `Name/Route/MarshalError`，**没有窗口维度**，结构上无法表达「哪个窗口能调哪些方法」。
2. 原实现的能力表本身不自洽：白名单 40 条 vs 实际注册 62 条，16 条真实调用会被自己拦掉。
   Go 侧的边界是「导出哪些方法」——22 条通道 = 18 个绑定方法，不存在字符串与方法的错位。
3. 风险面已收敛：能发 bindings 的只有加载我方 asset origin 的窗口。浏览器视图/插件内容
   走 2e 的独立机制，不进这张绑定表。

**唯一实质降级**：`quick-ask-submit` 的「sender 必须是 quick-ask 窗」校验（`main.cjs:2555-2562`）
无法保留。快问窗现在也能调 `Restart` 等绑定方法，但它跑的是我方页面。

### G12 关闭依据（2d 实测）

Wails v3.1.0 **没有** `shell.openPath` / `showItemInFolder` 的等价物。2d 组自实现打开动作：

- 文件：`rundll32 url.dll,FileProtocolHandler <path>`
- 定位：`explorer /select,<path>`

UAC 与关联程序细节未实测，`.msi` 之类会正常弹安装器。路径白名单校验仍在 Go 侧完成
（`open-path-guard` 的 8 个 reason 文案逐字保留），打开动作只是最后一步。

### G12 延伸（2f 实测，降级已接受）

| 能力 | 降级 | 影响 |
|---|---|---|
| `shell-graphics` | `features` 恒空、`ok=false` | Wails 无 GPU 特性 API。诊断页少一栏，不影响功能 |
| `shell-process-memory` | 进程类型按映像名近似（本进程→Browser、`msedgewebview2.exe`→Tab、其余→Utility） | 内存归因粒度变粗 |
| 会话存储擦除（G8） | 删整个 WebView2 profile 目录，不做分区级清理 | 范围更大不是更小；探不到目录时 warning + 排入补删 |
| 插件 scheme | `chiron-plugin://` 改为挂 asset 路由前缀 + `RewriteURL` 改写 | P4 的中间件接这一处 |

## B. 已确认有等价物、不造垫片（10 条）

`ExecJS`（`webview_window.go:701`）、`GlobalShortcutManager`（`global_shortcut_manager.go:100`）、
`Clipboard.SetText`（`clipboard.go:18`）、`SystemTray.SetLabel/SetTooltip`（`systemtray.go:121/302`）、
`OnWindowEvent`（`:981`）、`pkg/updater` 等。

## C. 功能降级（3 条，产品已确认接受，P3 补资源）

| # | 降级 | 原因 | 处置 |
|---|---|---|---|
| D1 | `open-setup` 只返回 `{ok:false,reason:"setup-page-missing"}` | `setup.html` 不在 P1 的 dist 里 | P3 把静态页打进 dist |
| D2 | WinRT Toast 拿不到点击回调 | Wails 无 Toast 点击事件 | 托盘菜单仍可唤回主窗；接受 |
| D3 | quick-ask 窗会回退渲染整个前端 | `quick-ask.html/js/css` 不在 dist 里 | P3 补资源，窗策略已全部落地 |

## D. 主动差异（2 条）

1. HTTP 探测加了 5s 客户端超时（源文件 `fetch` 无超时）。健康或明确故障时行为一致；
   好处是「端口半死」不会把 90s 的网关循环再拖长。若要逐字节等价，改回无超时。

2. **数据目录加固改为异步**（`device.ServiceStartup`）。原因：`icacls <dir> /grant:r *SID:(OI)(CI)F`
   会把继承标志递归传播到既有子对象，实测在 60328 个文件的 userData 目录上数分钟不返回。
   同步执行会一直挡住窗口创建——现场症状是进程存活但 `MainWindowHandle=0`，
   子进程 `icacls.exe` 长期挂起，而**所有单元测试仍然是绿的**（单测不覆盖启动阻塞）。

   异步在此安全：闸门初始关闭（fail-closed），加固完成前敏感写入被拒，完成后自动放行。

   后续优化（未做）：用 `SetNamedSecurityInfo` 只设目录自身 ACE（不遍历子对象），
   新子对象靠继承拿到权限；存量 6 万文件的 ACL 仍保留原状态，与 Electron 行为一致。

## E. 源文件既有缺陷（迁移时保留原行为，P5 前决定是否修）

2b 组实测，按严重度排：

| # | 位置 | 事实 |
|---|---|---|
| A | `local-stack.cjs:1596` | 引导器**超时或 error** 时 `catch` 不执行，进程不被回收，泄漏并占住 dataDir |
| B | `local-stack.cjs:348-351` | 读 `parsed.code`/`parsed.log` 但 `parseLauncherLine` 从不返回这两个字段 → 死代码 |
| C | `local-stack.cjs:1265-1267` | `state.engine` 在就绪轮询**之前**赋值，启动失败时 `getStackState()` 会报一个已死的引擎 |
| D | `components.cjs:289-302` | `attempted` 里塞合成记录，`some()` 永远匹配不上真实路径（只影响错误文案） |
| E | `runtime-install.cjs:1237` | 一行两条语句（lint 级），已拆成正常两行 |
| F | `local-stack.cjs:1505` | `mtimeMs` 平局取遍历顺序后者（任意但无害） |

A 是唯一有运行期影响的，建议 P5 前修掉。

### 2d 组实测的源缺陷（19 条，只记 A 级与需决策项）

| # | 位置 | 事实 | 决策 |
|---|---|---|---|
| A1 | `data-dir-acl.cjs:137,153` | 用 UTF-8 解码 icacls 的 **OEM 代码页**输出。中文/日文用户名变乱码 → 账户自己被判成非授权 → `/remove:g <乱码>` 必失败 → `acl-residual` → **敏感闸门永久关闭，token 与模型密钥全部写不进去** | **已修**：审计改走 Windows API（`GetNamedSecurityInfoW` + `GetAce` + `ConvertSidToStringSidW`），判定只认 SID，名字仅用于人读报告；`grant`/`remove` 用 `*SID` 形式，入参不含账户名；icacls 文本只作 API 失败时的诊断回退，且按 `CP_OEMCP` 解码。零新依赖 |
| A2 | `data-dir-acl.cjs:28,143` | `/inheritance:r` 切断整条继承链，继承来的 DENY 与上层组策略一起丢 | 已按安全底线改掉，**产品确认接受差异** |
| A3 | `data-dir-acl.cjs:165-170` | 对不在允许名单的 DENY 条目执行 `/remove:d`，主动放宽权限 | 同上，保留 deny 并单独报告 |
| A4 | `approved-roots.cjs:127` | `persist()` 返回值被忽略，落盘失败仍返回 `{ok:true}`，重启后授权消失 | Go 侧已修（`persist-failed` + 内存回滚） |
| A5 | `device-fs.cjs:735` | device-id 落盘失败仍返回内存 id，重启后设备身份漂移，服务端当新设备 | 记录，P5 前定 |

B 级 6 条（load 不复核导致可写 `"root":"C:\\"` 覆盖全盘、open-path 批准不落盘、
`hardenDataDir` 不校验目标、两次 icacls 非原子、允许集合缺 Administrators、
两份 git 前缀清单不一致）与 C 级 8 条（遍历顺序、截断精度、ENOENT 吞掉等）
详见 2d 组回复，均未擅自改语义、不影响闸门正确性。

### 2f 组实测的源缺陷（8 条）

| # | 位置 | 事实 | 决策 |
|---|---|---|---|
| D1 | `main.cjs:2044-2056`+`2088` | `job.signature` **从未被赋值**，而 `gateInstallerLaunch` 必须验签：配了公钥→`missing-signature`，没配→`no-public-key`。**安装包永远不会启动** | **修**：签名可选。有签名则验（fail-closed）；无签名且未配公钥则跳过并在作业状态显式标记 `signatureSkipped` |
| D2 | `main.cjs:2049` vs `2040` | `latest.yml` 路径 tag 为空 → URL 前缀 `/releases/latest/download/` 与 `validUpdateJob` 要求的 `/releases/download/` 不匹配 → 最常用的「检查→安装」直接 `no-update` | **修**：统一前缀判定或解析真实 tag，加完整链路用例 |
| D3 | `wipe-data.cjs:67-77` | 擦除表缺 `two-factor.bin` 与 `device-key.pem` → 照抄会留下可用的 2FA 种子与设备私钥 | **已扩展**（覆盖只扩不缩，另加旧 userData 与 `wipe-pending.json`） |
| D4 | `wipe-data.cjs:50-54` | userData 拿不到时**在删掉会话存储和 token 之后**才抛错，状态不一致 | 已改：先取目录，失败即零删除 |
| D5 | `config.cjs:87-91` | `writeFileSync` 原地截断，写一半掉电丢全部设置 | 已改原子写（tmp+rename） |
| D6 | `plugin-host.cjs:87-98` | `pkg.path` 直接 resolve 拼根，清单可写 `"path": "../../.."` 把服务范围移出插件根 | 已加 `uiRoot ∈ root` containment |
| D7 | `update-check.cjs:31-33` | `path` 回退分支把 `sha512` 置空，后续又以「缓存安装包缺少摘要」拒绝 | 记录，与 D2 一并处理 |
| D8 | `update-check.cjs:109` | 未设 `CHIRON_UPDATE_CHANNEL` 时 `channel === ''` 被判「允许预发布」，全新安装会推荐 rc 版 | **修**：默认 `stable` |

D1+D2 叠加的后果：**原实现的自动更新 100% 不可用**，用户只能手动下载重装。
这是重构顺带发现的最高价值问题之一。

`pkg/updater` 评估结论：它的换装模型是「覆盖当前 exe 再重启」，不适用于 NSIS 安装器分发，
且不读 `latest.yml`（丢 sha512）、自带 updater 窗口会改产品交互。**不用它**，
自实现保留断点续传、sha512 校验、作业状态落盘、缓存复用。

## F. 未实测项

### P4-2 的 SSE 桥：代码完成，端到端未验证

`src/api/sseBridge.ts` 已把会话事件流（`?session_id=`）与用户交互流
（`/v1/agent/interactions/stream`）改成 Wails Events，`openEventStream` 在
`bridgeableStream()` 命中时优先走它、否则回退 fetch。

**未验证的部分**：端到端没有跑起来。原因不是代码问题——未登录状态下前端根本不建立
事件流（实测：整轮启动里 Go 侧一次 `sse subscribed` 都没有，8080 上 Established 连接数也是 0）。

要验证需要：登录后打开一个会话，确认 Go 侧出现 `sse subscribed`、前端能收到流式消息、
断线重连后 `Replay` 补上缺口。

已验证的相关事实：`StreamService.Subscribe('')` 经 CDP 调用返回 `{"ok":true,"subId":"wails-1"}`。

### 测试稳定性：`internal/shell/stack` 是 flaky 的

该包用真实子进程 + 真实端口验证启动/停止顺序，机器负载高时会超时失败：

| 运行场景 | 耗时 | 结果 |
|---|---|---|
| 单独跑 | 6.3s / 19.6s / 23.1s | ok |
| 与 6 个包并发跑 + 后台 agent 占 CPU | 82.5s | **FAIL** |
| 同样的并发场景后单独重跑 | 23.1s | ok |

`go test ./...` 一次跑全仓时它可能因此变红，不代表真实回归。CI 上要么给这个包更多超时，
要么串行跑。真回归判定：单独 `go test ./internal/shell/stack/ -count=1` 通过即可。
- 真实 embedded PG / Redis / `chiron.exe` / python-engine / xerj / `uv venv` 一次都没跑。
  2b 的「从零冷启动」只在假组件上验证了顺序、超时、回收、环境注入。
- `desktop:runtime-stage` / `desktop:engine-crash` 只验证到 emitter 调用，真窗口
  `Event.Emit` → 前端订阅归 P3。
- 非 Windows 分支未编译（go.sum 缺 wails 的 linux/darwin 依赖，既有状态）。
- `go test -race` 不可用（`CGO_ENABLED=0`）。
