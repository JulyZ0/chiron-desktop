# Chiron Desktop 重构大纲：混合架构 → Wails v3.1.0

## 终态

单入口 Go 二进制（Wails v3.1.0 + 内嵌 WebView2），Vue 前端作为嵌入资源，本地通信走 Wails Service 绑定，
Python 引擎作为受管 sidecar 逐步收缩直到消失。

```
chiron-desktop.exe
├── Wails application (Go)
│   ├── Services ──→ Vue 前端 (Wails bind)
│   └── HTTP server ──→ 远程客户端 / CLI（保留）
└── python-engine (sidecar，逐子系统迁走后删除)
```

## 现状（实测）

| 层 | 规模 | 位置 |
|---|---|---|
| Electron 壳 | 60 个 .cjs，约 17 000 行 | `frontend-vue/electron/` |
| Vue 前端 | 492 文件，127 007 行 | `frontend-vue/src/` |
| Go 网关 | `internal/api` 206 文件；路由集中在 `gateway_router.go` + `routes_*.go` | `internal/` |
| Python 引擎 | 499 文件，123 557 行；入口 `python-engine/app/main.py` | `python-engine/` |
| 本地栈编排 | Python 启动器（embedded PG / Redis / 迁移） | `desktop-local/` |

三个既有事实决定了整个路线，不重复验证：

1. 前端取地址只认一个口：`API_URL = window.chironDesktop?.apiUrl || VITE_API_URL`（`src/api/index.ts:38`）。
2. `vite.config.ts` 桌面模式已设 `base: './'`，dist 可直接喂给 `//go:embed`。
3. `internal/api` 的路由是标准 `http.Handler` 树，可在进程内复用，不需要重写。

## 两阶段路线

**阶段一（换壳）** — Wails 取代 Electron，进程拓扑不变。Go 壳仍拉起网关与引擎，前端仍走 HTTP。
目标是让 Electron 的 60 个 .cjs 全部有 Go 对等实现，然后删掉它们。

**阶段二（合并）** — 网关 handler 树在进程内暴露为 Wails Service，本地调用不再经 TCP。
远程模式保留同一个 handler 树的 HTTP 监听。两态共用一份业务代码。

阶段二的手段（不重写 206 个 handler 文件）：498 条路由分三档——466 条整包走
`httptest` 桥，27 条流式走 `Write` 回调，5 条 SSE/WS 走 Events 与 Service。
细节与鉴权约束见 `plans/04-gateway.md`。

一条硬约束：`NewGatewayRouter` 构建即产生副作用且 `ServeMux` 重复 pattern 会 panic，
**handler 树全程只构建一次**，local/remote 两态共享同一实例，开关只控制监听器。

## 阶段划分

| 阶段 | 目标 | 验收 | 并行方式 |
|---|---|---|---|
| **P0** 清债 | 删文档/测试/注释/工作流 | `go build`、`vue-tsc` 通过 | 已完成 |
| **P1** 骨架 | Wails 窗口能开、加载 dist、调通 1 个 Service | `wails3 dev` 起窗、首页渲染、探针调用返回 | 骨架串行 + 3 路只读盘点并行 |
| **P2** 壳迁移 | Electron 每个 .cjs 有 Go 对等实现 | IPC 面清单 100% 勾选，行为等价 | 6 组并行（见下方边界） |
| **P3** 前端桥接 | `window.chironDesktop` shim 指向 Wails | 前端源码零改动跑通全部页面 | shim 串行 |
| **P4** 网关合并 | 本地无监听端口 | 本地模式功能等价，端口扫描为空 | 串行为主，桥与 handler 分组并行 |
| **P5** 删壳 | `frontend-vue/electron/` 消失 | `wails3 build` 产出可安装包 | 串行 |
| **P6** Python 收缩 | 逐子系统迁 Go | 每步「实现完成」可运行；入边归零后才「删除完成」 | 一次一步，拓扑序 |

阶段之间串行。每个阶段必须留下可运行产物，不允许跨阶段半成品并存。

## P2 并行边界（文件所有权）

同时最多 4 个 agent 写代码，每个 agent 独占一组文件，禁止跨组改文件。

| 组 | 迁移对象 | 新代码落点 | 独占 |
|---|---|---|---|
| 2a 窗口生命周期 | `main.cjs`、`window-state`、`tray-badge`、`global-shortcut`、`components` | `internal/shell/window/` | 是 |
| 2b 本地栈编排 | `local-stack`、`supervisor`、`runtime-install`、`runtime-probe`、`runtime-state`、`proc-tree`、`mount-deps`、`engine-env` | `internal/shell/stack/` | 是 |
| 2c 安全与凭据 | `secrets`、`token-store`、`token-origin`、`totp`、`two-factor`、`windows-hello`、`device-identity`、`account-verify`、`sensitive-store-gate`、`mode-switch` | `internal/shell/secure/` | 是 |
| 2d 设备与文件 | `device-fs`、`approved-roots`、`open-path-guard`、`data-dir-acl`、`device-browser` | `internal/shell/device/` | 是 |
| 2e 浏览器视图 | `browser-view`、`browser-cdp`、`browser-highlight*`、`device-browser` | `internal/shell/webview/` | 是 |
| 2f 更新与诊断 | `update-check`、`update-manifest`、`shell-diagnostics`、`wipe-data`、`config`、`defaults`、`plugin-host`、`inference-proxy`、`captcha-csp`、`api-url-policy` | `internal/shell/ops/` | 是 |

公共契约（`internal/shell/api/` 的 Service 接口定义、`go.mod`、`go.sum`、`cmd/chiron-desktop/`）
只由 P1 骨架负责人修改。各组要新增依赖，先在组内用标准库实现，确实不行再申请。

`device-browser` 同时出现在 2d 与 2e —— 归 2e，2d 只读。

## P6 Python → Go 的迁移规则

**实现序与删除序分离**，这是本阶段唯一的设计原则。详见 `plans/06-python.md`。

- 实现序 = 拓扑序：从零依赖往上，每步只做「Go 落地 + 双跑对拍」
- 删除序 = 反向拓扑：某目录的入边归零后才删它
- 中间态允许「Go 已实现、Python 仍在跑」，这是设计不是欠债

三条硬约束，来自 `inventory-python.md` 的实测依赖图：

1. `{agent, knowledge, memory, subagent, tools}` 构成强连通分量，互引且无拓扑序。
   必须先拆三处接缝才能迁，先拆再谈顺序。
2. `observability` 零依赖、被 10 个包引用 —— 唯一干净起点，它不是第一个迁的，是第一个证明通路能跑通的。
3. `gateway` 必须早于 `providers`（11 条跨包顶层边）。反过来做，Go 版 providers 只是个转发壳。

不按目录顺序迁，按拓扑序迁。

## 不做什么

- 不重写 `internal/api` 的 handler（用进程内桥）
- 不改 Vue 业务代码（只加一层 shim）
- 不为 Wails 重做 UI 组件库（ant-design-vue 保留）
- 不在 P1–P5 期间动 Python 引擎内部
- 不引入 Wails v3.2 nightly
- 不做多窗口并行开发（先单窗口跑通）
- 不保留 Electron 兼容层（P5 删干净，不留 fallback 分支）

## 风险与回滚

| 风险 | 处置 |
|---|---|
| ~~Wails 需要 CGO~~ | **已证伪**：Wails v3.1.0 的 Windows 后端是纯 Go（`pkg/application/*_windows.go` 无 `import "C"`，WebView2 走 `go-ole` COM）。实测 `CGO_ENABLED=0` + 无 gcc 可构建。将来引入需 cgo 的库（如 sqlite 驱动）才需要 mingw |
| 二进制 143.5 MB | dist 全量嵌入（155.7 MB）。P5 打包时决定是否剔除 `.br`/`.gz` 冗余与 vendor 大件 |
| `go build ./...` 依赖 `cmd/chiron-desktop/dist/` 存在 | dist 不入库，新克隆直接 build 会报 `pattern all:dist: no matching files found`。统一走 `wails3 task build`（deps 了 sync-assets），或先跑 `cmd/chiron-desktop/scripts/sync-assets.ps1` |
| Wails v3.1.0 缺少某项 Electron 能力 | 已在 `plans/inventory-ipc.md` 定位 4 条真缺口（G5/G6/G8/G11）。先在 2a/2e 组内做能力探测与替代方案验证，不改架构 |
| 内嵌 WebView2 与 Chromium 行为差异 | P3 立一份差异清单，逐条验证，不做兼容垫片 |
| 进程内桥破坏流式 | 498 条路由分三档，流式 32 条单列，P4 有独立验收项 |
| 迁移中途不可运行 | 每阶段独立分支，`pre-refactor-snapshot-20261209` 是总回退点 |

## 文档索引

| 文件 | 内容 |
|---|---|
| `plans/01-skeleton.md` | P1 Wails 骨架 |
| `plans/02-shell.md` | P2 壳迁移 6 组 |
| `plans/03-bridge.md` | P3 前端 shim |
| `plans/04-gateway.md` | P4 网关合并 |
| `plans/05-removal.md` | P5 删 Electron |
| `plans/06-python.md` | P6 Python 收缩 |
| `plans/inventory-ipc.md` | Electron IPC 面清单（P1 产出） |
| `plans/inventory-gateway.md` | Go 路由与契约清单（P1 产出） |
| `plans/inventory-python.md` | Python 子系统清单（P1 产出） |
| `plans/gaps.md` | 能力缺口与降级台账（P5 收尾前必须逐条关闭） |
