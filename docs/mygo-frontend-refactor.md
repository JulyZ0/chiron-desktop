# 前端重构 PRD：用 MyGo 原生 UI 重写 Vue 3 前端

> 状态：待评审。本文只定义要做什么、为什么、怎么验收，不含施工排期。
> 修改后请跑 `go run ./cmd/chiron-check doclinks`。

## 1. 背景与目标

当前桌面端是 **Wails v3 壳 + Vue 3 前端（165 个 `.vue`）**。目标是把界面层整体换成
**MyGo（`github.com/egoist/mygo`）的 `package ui` 原生 UI**：视图用 Go 写，由 MyGo
自绘（GPU），**不再有 HTML / JavaScript / WebView**。

**后端契约不动**：`internal/api` 的 498 条路由、SSE 事件名与字段、`internal/agent`
代理循环、本地栈（PG/Redis）、检查点、运行注册表都保持现状。前端由「HTTP 客户端」
变成「同进程调用者」，但语义必须等价。

### 目标（可验收）

1. 主窗口、快速提问窗、托盘、全局快捷键、原生通知、文件对话框全部由 MyGo 提供。
2. 聊天页（核心路径）达到与现版功能等价：流式文本、思考块、工具调用/结果、
   审批与回答、todo 面板、上下文压缩事件、目标续跑、子代理流、断线重连等价语义。
3. 剩余 45 个视图（管理后台、知识库、记忆、媒体、市场、计费、插件等）逐个迁完，
   每迁一个就从 `frontend-vue` 删除对应代码。
4. 三语（zh-CN / en-US / ar，各 3968 键）全部保留，RTL（ar）不回归。
5. 桌面二进制不再嵌入 `frontend-vue/dist`，安装包不再含 Node/前端产物。

### 非目标

| 不做 | 原因 |
|---|---|
| 改网关路由 / 改 SSE 事件契约 / 改 DB schema | 契约是跨端（Web 与 CLI）共用的 |
| 保留 Vue 作为「B 方案」长期并存 | 双份 UI 维护成本翻倍，且 Wails 与 MyGo 两套壳会互相抢主线程 |
| 重做设计语言（配色、字体、间距体系） | 本次是**重写载体**，不是重新设计；token 尽量原样搬 |
| 多平台交付 | 当前只交付 Windows 壳 |
| 用 `ui.WebView` 把整页嵌回去当捷径 | 等于没换，只把问题藏进混排窗口 |

## 2. 现状基线（2026-06 实测）

统计脚本（一次性，未入库）对 `frontend-vue/` 计数：

| 面 | 数量 |
|---|---|
| `.vue` | 165 个 / 67,040 行 / 2,093 KB |
| `.ts` | 248 个 / 36,286 行 / 1,496 KB |
| `.css` | 2 个 / 3,228 行 |
| `src/` 合计 | 约 106,600 行 |
| `components/` | 152 个文件（109 `.vue` + 43 `.ts`）/ 37,917 行 |
| `views/` | 70 个文件（55 `.vue` + 15 `.ts`）/ 35,198 行 |
| `composables/` | 36 个 / 3,909 行 |
| `api/` | 34 个 / 7,416 行 |
| `stores/` | 5 个 / 1,697 行 |
| `utils/` | 44 个 / 3,018 行 |
| `locales/` | 54 个 / 12,492 行（3 语 × 18 文件，各 3968 键） |
| 路由 | 46 条 `path:`（含 19 条 `/admin` 子路由） |
| 前端调用的 `/v1` 路径 | 234 条（分布于 68 个文件，395 处 `api.*` 调用） |
| UI 守卫脚本 | `check:ui` 12 步（z-index / theme token / motion / 字号棘轮 / i18n ×3 / a11y / 滚动 / RTL） |

### 依赖面（迁走后这些依赖全部消失）

| 依赖 | 引用文件数 | 迁移难点 |
|---|---|---|
| `ant-design-vue` | 114（`<a-*>` 标签 262 处 / 14 个文件） | 表格、表单、下拉、Modal、message 全部要自建 |
| `vue-i18n` | 129 | 迁到 Go 端本地化表 |
| `vue-router` | 37 | Go 端 `ui.Router` |
| `pinia` | 7 | Go 端状态结构体 |
| `@vue-flow/*` | 2 | 会话地图画布（`views/sessionmap/`）要重画 |
| `mermaid` / `katex` / `markdown-it` | 3 / 2 / 4 | 由 `ui/markdown` 覆盖大部分；mermaid、数学公式是缺口 |
| `echarts` | 1 | 由 `ui/chart` 覆盖柱/线/面积；仪表盘类要自绘 |
| `dayjs` | 6 | Go `time` + 本地化格式化 |
| `qrcode` / `dompurify` / `highlight.js` | 3 / 4 / 2 | 二维码需自建；`ui/markdown` 自带高亮 |

### 重量级静态资源（`frontend-vue/public/wasm/`，共 36 MB）

- `typst_ts_web_compiler_bg.wasm` 28.3 MB + renderer 0.97 MB + 17 个字体文件（8.5 MB）→ Typst 排版预览
- `occt-import-js.wasm` 7.6 MB → 3D 模型（STEP/IGES）预览
- 另有 `sw.js`（Service Worker）、`pdfParse.worker.ts`（Web Worker）

这三项**没有 Go 原生等价物**，只能走 `ui.WebView` 混排窗口或放弃（见 §5 缺口 G7）。

### MyGo 侧已核实的能力（pkg.go.dev，2026-06）

| 能力 | 结论 |
|---|---|
| 包与版本 | `github.com/egoist/mygo` v0.11.1；另有社区 fork `auron-labs/mygo` v0.18.0 |
| 许可 | MIT（上游与 fork 同） |
| 构建 | 纯 Go、**无 cgo**；`go build` 即出单文件二进制 |
| **Go 版本** | 上游 README 要求 **Go 1.27.3+**，而本项目 `go.mod` 钉在 **1.26.12** → 冲突（见 R1） |
| 原生 UI | `ui` 包：`Column/Row/Grid/Scroll/Split/Tabs/Table/List/Form/Modal/Toast/…`，每帧由 view 函数重建，状态在 signals |
| 长文本 | `ui/markdown`：`View`（完整）/ `Stream`（流式，带 `Revealed` 渐显）；`ui/editor`：代码编辑器 + `DiffView` |
| 图表 | `ui/chart`：`Plot/Axes/Rect/Line/Area`，无现成仪表盘/雷达 |
| WebView 混排 | `ui.WebView(v NativeWebView)` 可把网页嵌进原生窗口；窗口可二选一或混合 |
| 路由 | `ui.Router` + `BackButton/ForwardButton` |
| 本地化 / 无障碍 | `Context.Locale/Region/Direction`、`Announce`、`Access*` 系列 |
| 测试 | `ui.Tester` 无窗口跑视图；`ui.Render` 出 `image.RGBA` |
| 桌面 API | 窗口/托盘/菜单/对话框/通知/剪贴板/全局快捷键/深链/文件监听/更新器 |
| 壳层 IPC | `mygo.Bind(service)` + `GenerateTypeScript` 生成 TS 客户端（有 web 前端时用） |

> **版本漂移警告**：上游 v0.11.1 的签名是 `ui.Column(c *ui.Context)` 风格，而 fork 的
> v0.18.0 已改成 signal 风格 `ui.Column().Style(...)`。选哪个版本必须在 M0 定死，
> 写进 `go.mod`，不允许 `@latest`。

### 现有 Wails 耦合面（要拆掉的）

- `internal/shell/**` 出现 `application.*` **49 个符号 / 225 处**；`cmd/chiron-desktop`
  另 10 个符号 / 18 处。主要集中在：窗口选项、服务注册、事件、托盘、菜单、快捷键。
- 绑定服务：`api.Probe`、`window`、`secure`（5 个）、`ops`（4 个）、`device`、
  `stack.Service`、`gatewaybridge.Service`、`gatewaybridge.StreamService`、
  `backendBootstrap`。
- 前端 shim：`internal/shell/bridge` 维护 **69 条 IPC 通道**（62 invoke + 7 event，
  `entries.go` 是唯一真源），启动时注入 `window.chironDesktop`。
- 进程内网关桥（`internal/shell/gatewaybridge`）：
  - `Service.Do` → 466 条普通路由（整包缓冲）
  - `Bridge.DoStream` → 27 条 chunked 路由
  - `StreamService.Subscribe/Unsubscribe/Replay` → 5 条 SSE/WS（`chiron:sse` 事件，
    订阅 `broadcast.Hub`，无 Last-Event-ID 自动重放）
  - 明确拒绝 `text/event-stream` 与 `101 Switching Protocols`（`ErrStreaming`/`ErrUpgrade`）
- 关键约束（`bridge.go` 注释，实测得出）：**handler 树只能构建一次**（`NewGatewayRouter`
  有 8 处副作用，ServeMux 重复 pattern 会 panic）；鉴权必须透传真 token；
  三档桥不合并。

## 3. 目标架构

```
chiron-desktop.exe（MyGo 单进程）
├── mygo.App（窗口 / 托盘 / 快捷键 / 通知 / 对话框）
├── app/ui/                 ← 新增：原生视图层（package ui）
│   ├── shell.go            主窗口、导航（ui.Router）、侧栏
│   ├── pages/              每个路由一个 View（chat / admin / knowledge / …）
│   ├── widgets/            自建控件：DataTable、Form、Modal、Toast、VirtualList
│   ├── store/              Go 状态（替代 pinia）：会话、鉴权、主题、设备
│   └── i18n/               Go 本地化表（替代 vue-i18n，3 语）
├── app/service/            ← 新增：UI 直接调用的应用服务
│   ├── gateway.go          调 internal/api 的 handler 树（同进程，不再走 JSON/HTTP 编解码）
│   ├── stream.go           订阅 broadcast.Hub（替代 SSE → Events 桥）
│   └── desktop.go          窗口/托盘/文件对话框/剪贴板
└── internal/…              ← 不动：api / agent / gateway / db / tools …
```

要点：

1. **进程内直调，不再有桥**。`gatewaybridge` 的 `Do`/`DoStream`/`Subscribe` 是
   「HTTP 语义 ↔ Wails 绑定」的适配层。原生 UI 与 `internal/api` 同进程，直接拿
   `http.Handler` 或直接调 Service 层即可；`internal/shell/bridge` 的 69 条通道
   全部消失（它们本来就是 Electron IPC 的兼容层）。
2. **SSE → 事件订阅**。`useChatSse`/`sseProjection` 的投影逻辑（事件 → 会话消息状态机）
   必须**逐条搬成 Go**，事件名与字段不变（`text`/`thinking`/`tool_call`/`tool_result`/
   `todo_updated`/`completion`/`usage`/`turn_stats`/`steer`/`session_renamed`/
   `goal_continuation`/`knowledge_retrieval`/`compaction`/`done`/`error`）。
3. **视图是每帧重建的立即模式**，不是 Vue 的响应式 DOM。`views/*.vue` 里
   `watch`/`computed` 的写法不能直译：状态放 store，视图读状态、发 action。
4. **表单/表格要自建**。`ui` 只给基础控件（`Table` 是轻量列表），`ant-design-vue`
   的表单校验、分页、列配置、树形选择要写一个 `widgets/` 通用层。
5. **i18n 迁到 Go**：`zh-CN/en-US/ar` 各 18 个文件 3968 键，原样转成 Go 的表；
   `check-i18n-*` 三个守卫脚本要改写成 `go run ./cmd/chiron-check i18n`。

## 4. 里程碑

| 阶段 | 内容 | 完成判据 |
|---|---|---|
| M0 探针 | 定死 MyGo 版本（上游 vs fork）；Go 工具链升到其要求；跑通「空窗口 + 托盘 + 主窗口切换」；`ui/markdown.Stream` 渲染一段流式回复 | 探针可 `go run` 启动，且 `go build ./...` 通过 |
| M1 壳层替换 | 用 MyGo 替换 Wails 窗口/托盘/快捷键/通知；`internal/shell/window` 的 22 条通道语义对齐 | 旧前端可挂在 MyGo webview 窗口上跑（过渡态），全部窗口行为一致 |
| M2 聊天页 | `ui/markdown` 流式 + 工具卡片 + 审批/回答 + todo + 压缩 + 子代理 + 断线恢复；事件投影 Go 化 | 与现版逐项对照清单全绿；15 类 SSE 事件的状态迁移无丢失 |
| M3 管理后台 | `/admin` 19 个子视图 + 通用 `widgets/`（表格、表单、弹窗、抽屉、Toast） | 19 个子页可增删改查 |
| M4 其余页面 | 知识库、记忆、媒体、市场、计费、插件、模型、计费、设置、欢迎/登录/分享/邀请 | 46 条路由全部可达 |
| M5 收尾 | 删 `frontend-vue/` 与 `cmd/chiron-desktop/dist`；删 `gatewaybridge`/`shell/bridge`；重写 `check:ui` 12 个守卫为 Go 检查；文档与 CI 更新 | `frontend-vue` 不再被任何 Go 代码引用；CI 全绿 |

## 5. 差距清单（功能 → MyGo 对应）

| # | 现能力 | 对应方案 |
|---|---|---|
| G1 | `ant-design-vue` 表格/表单/Modal/message | **自建 `widgets/`**（M3 前置，工作量最大） |
| G2 | `vue-i18n` 3 语 3968 键 | Go 本地化表 + `Context.Locale`；ar 的 RTL 用 `Context.Direction` |
| G3 | `@vue-flow` 会话地图画布 | 自绘（`ui.Canvas`/`Draw` + 命中测试） |
| G4 | `mermaid` 图 | **缺口**：无 Go 渲染器；先降级为代码块，或走混排 WebView |
| G5 | `katex` 数学公式 | **缺口**：`ui/markdown` 无公式扩展；需自写或 WebView 兜底 |
| G6 | `echarts` 指标图 | `ui/chart` 覆盖柱/线/面积；仪表盘自绘 |
| G7 | Typst / 3D 模型 / PDF 预览（36 MB wasm） | **缺口**：只能 `ui.WebView` 混排窗口，或降级为「下载/系统打开」 |
| G8 | `sw.js`、Web Worker、`localStorage` | 原生 UI 里不存在；状态落 Go 侧，会话/配置落 PG |
| G9 | 剪贴板、文件选择、拖放、通知 | MyGo 桌面 API 直接有；`ui` 有 drag/drop |
| G10 | 快捷键（`useKeyboardShortcuts`） | `Context.OnShortcut` / `OnWindowShortcut` |
| G11 | 无头测试（5 个 vitest） | `ui.Tester` 重写 |
| G12 | 12 个 UI 守卫脚本（z-index/theme/motion/字号/a11y/RTL/滚动） | 重写为 Go 检查；token 体系直接搬常量 |

## 6. 验收标准

1. `go build ./... && go vet ./...` 通过；二进制不再含 `dist/` 资源。
2. 聊天页端到端：发送 → 流式文本 → 工具调用 → 审批 → 结果 → 完成；
   断网/重启后会话可恢复；15 种 SSE 事件全部有对应状态迁移。
3. 46 条路由全部可达，无死链；管理后台 19 个子页 CRUD 可用。
4. 三语切换生效，ar 下布局镜像正确。
5. 键盘可达：焦点可见、Tab 序合理、屏幕阅读器可读（对照 `a11y-baseline.json`）。
6. 大列表（≥1000 条会话/文件）滚动不卡：虚拟化可用。
7. 现有 Go 全部测试通过（`go test ./internal/... ./cmd/... -count=1`）；
   新增 `ui.Tester` 视图测试覆盖聊天页与通用控件。
8. `chiron-check doclinks/encoding/gofmt` 通过。

## 7. 风险与缓解

| # | 风险 | 影响 | 缓解 |
|---|---|---|---|
| R1 | **MyGo 要求 Go 1.27.3+，项目钉 1.26.12** | 高：升工具链牵动 CI、`go.mod`、README 徽章、`govulncheck` 结论 | M0 第一件事就升并跑全量检查；若不允许升，则改用满足 1.26 的 MyGo 版本或 fork |
| R2 | **版本漂移**：上游 v0.11.1 与 fork v0.18.0 API 不兼容 | 高：中途换版本等于重写视图 | M0 锁版本；只在自己 fork 上跟进 |
| R3 | 压平工作量：约 10.6 万行 Vue/TS + 12 个自建控件 | 高：这是数量级重写，不是重构 | 先做 M2 聊天页验证成本，再决定剩余页面的优先级；页面按访问量排序 |
| R4 | MyGo 生态年轻（v0.x），控件/文档不全 | 中高：缺的都要自建 | M0 探针先把关键路径（流式 markdown、虚拟列表、表格、快捷键）打通再动全量 |
| R5 | 立即模式每帧重建，长列表/高频流式性能 | 中 | 用虚拟化 + 局部刷新 + `After/Invalidate`；以「1000 条列表滚动」为基准 |
| R6 | 3 个重量级预览能力（Typst/3D/PDF）无 Go 等价 | 中 | 明确降级策略：默认「外部打开」，需要内嵌时用 `ui.WebView` 混排并接受 WebView 依赖 |
| R7 | Wails 与 MyGo 同进程过渡期冲突（两套主线程循环） | 中 | M1 一次性切壳，不做双壳共存；过渡期只允许「MyGo 壳 + webview 页」 |
| R8 | 丢掉 12 个 UI 守卫（a11y、RTL、字号、z-index） | 中 | M5 之前按 1:1 重写为 Go 检查，不删基线 |
| R9 | 用户可见回退：快捷键、托盘行为、深浅色 | 中 | M1 出行为对照表，逐条勾 |

## 8. 未决问题（需要决策）

1. Go 工具链能否升到 MyGo 要求的版本（R1）？
2. 用上游 `egoist/mygo` 还是 `auron-labs/mygo` fork（R2）？
3. Typst / 3D / PDF 预览：降级为外部打开，还是保留混排 WebView（G7）？
4. 会话消息里的数学公式怎么处理（G5）？
5. 是否接受「M2 聊天页做完再评估剩余页面」的分批推进，而不是一次性排全量？

## 相关文档

- [架构](architecture.md)
- [路线图](roadmap.md)
- [性能基线](performance.md)
- [CI](ci.md)
