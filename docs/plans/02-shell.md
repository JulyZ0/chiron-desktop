# P2 — 壳迁移（Electron → Go）

前置：P1 验收通过。六组共用 P1 的骨架，并行推进，互不跨组改文件。

## 通用规则

- 每组在 `internal/shell/<组名>/` 内自洽，对外只暴露一个 `Service` 结构体
- 组间不互相 import，需要共享的类型放 `internal/shell/api/`（由 P1 负责人维护）
- 每组先读自己的 .cjs 源码，逐函数确认行为，再写 Go
- 平台差异（Windows 优先）用 `_windows.go` / `_other.go` 分文件，不用运行时 if
- 能力缺失不自己造垫片，记入 `plans/inventory-ipc.md` 的缺口表

## 2a 窗口生命周期

| 源 | 落点 |
|---|---|
| `main.cjs`（窗口创建/关闭/单实例/协议注册） | `internal/shell/window/app.go` |
| `window-state.cjs` | `internal/shell/window/state.go` |
| `tray-badge.cjs` | `internal/shell/window/tray.go` |
| `global-shortcut.cjs` | `internal/shell/window/shortcut.go` |

`components.cjs` 不归本组。实测全文 0 处 `Menu|dialog|Tray|clipboard|Notification`，
它是 `desktop-local` 引导器（`prepareCoreLaunch` / `ensureRuntime` / `buildCoreEnv` / `pickFreePort` /
`killProcessTree`），归 2b。原生菜单与对话框实际在 `main.cjs:2365-2407` / `2849-2870`，进本组 `native.go`。

验收：单实例、窗口位置持久化、托盘角标、全局快捷键、原生菜单与对话框全部等价。

**标题栏决策（已确认）**：P2 阶段默认 `native` 系统标题栏，P3 的 shim 落地后翻回 `custom`。
原 Electron 默认就是 `custom`（自绘 Frameless），但自绘可拖区依赖 P3 的 shim；P2 期间用
`custom` 会让窗口没有关闭按钮、不能拖动，P2 验收无法真跑。过渡开关：
`--chiron-titlebar=native|inset|custom` 与 `CHIRON_TITLEBAR` 环境变量。

本组已关闭 G11，理由见 `plans/gaps.md §A`。

## 2b 本地栈编排

| 源 | 落点 |
|---|---|
| `local-stack.cjs`（1 932 行，PG/Redis/gateway 生命周期） | `internal/shell/stack/stack.go` |
| `supervisor.cjs` | `internal/shell/stack/supervisor.go` |
| `runtime-install.cjs`（896 行） | `internal/shell/stack/install.go` |
| `runtime-probe.cjs`、`runtime-state.cjs` | `internal/shell/stack/probe.go` |
| `proc-tree.cjs` | `internal/shell/stack/proctree_windows.go` |
| `mount-deps.cjs`、`engine-env.cjs` | `internal/shell/stack/env.go` |
| `components.cjs`（789 行） | `internal/shell/stack/components.go` |

`components.cjs` 由 2a 实测纠正后归本组：它不是原生菜单，是 `desktop-local` 引导器
（`prepareCoreLaunch` / `ensureRuntime` / `inspectKnowledgeServiceRuntime` / `buildCoreEnv` /
`pickFreePort` / `killProcessTree`）。

验收：冷启动能从零拉起 PG+Redis+网关+引擎；异常退出能按逆序收尸；环境变量注入与 `local-stack.cjs` 逐条对齐。

## 2c 安全与凭据

| 源 | 落点 |
|---|---|
| `secrets.cjs`、`token-store.cjs`、`token-origin.cjs` | `internal/shell/secure/store.go` |
| `totp.cjs`、`two-factor.cjs` | `internal/shell/secure/twofactor.go` |
| `windows-hello.cjs` | `internal/shell/secure/hello_windows.go` |
| `device-identity.cjs`、`account-verify.cjs` | `internal/shell/secure/identity.go` |
| `sensitive-store-gate.cjs`、`mode-switch.cjs` | `internal/shell/secure/gate.go` |

验收：凭据落盘位置与权限位不变；TOTP 与 2FA 流程等价；Hello 不可用时降级路径一致。

## 2d 设备与文件

| 源 | 落点 |
|---|---|
| `device-fs.cjs`（963 行） | `internal/shell/device/fs.go` |
| `approved-roots.cjs` | `internal/shell/device/roots.go` |
| `open-path-guard.cjs` | `internal/shell/device/openguard.go` |
| `data-dir-acl.cjs` | `internal/shell/device/acl_windows.go` |

验收：路径白名单拒绝行为一致；ACL 修复逻辑等价；越界访问必须失败而不是静默放行。

附加范围（P4 依赖本组）：`GET /ws/device-fs` 是全网关唯一一条 WebSocket
（`internal/api/device_fs.go:538-572`，需要 `Hijacker`），进程内桥支持不了。
本组需把 device-fs 的能力直接暴露成 Wails Service 方法，供前端 device-fs 客户端调用。
P4 的 4d 依赖这个产出。

## 2e 浏览器视图

| 源 | 落点 |
|---|---|
| `browser-view.cjs`（279 行） | `internal/shell/webview/view.go` |
| `browser-cdp.cjs` | `internal/shell/webview/cdp.go` |
| `browser-highlight.cjs`、`browser-highlight-server.cjs` | `internal/shell/webview/highlight.go` |
| `device-browser.cjs`（298 行） | `internal/shell/webview/browser.go` |

验收：内嵌浏览视图可开、可导航、CDP 模式下认领既有页面（沿用最近一次修复的行为）；高亮注入脚本与现在输出等价。

## 2f 更新与诊断

| 源 | 落点 |
|---|---|
| `update-check.cjs`、`update-manifest.cjs` | `internal/shell/ops/update.go` |
| `shell-diagnostics.cjs` | `internal/shell/ops/diag.go` |
| `wipe-data.cjs` | `internal/shell/ops/wipe.go` |
| `config.cjs`、`defaults.cjs` | `internal/shell/ops/config.go` |
| `plugin-host.cjs` | `internal/shell/ops/pluginhost.go` |
| `captcha-csp.cjs`、`api-url-policy.cjs` | `internal/shell/ops/policy.go` |

`inference-proxy.cjs`（395 行）不迁：全目录无 `require` 引用，也没有任何 IPC 通道指向它，
是死模块。P5 随 Electron 一起删除，不写 Go 对等实现。
`ipc-guard.cjs` 归本组，但**不照抄**：它的白名单与实际注册不一致（见下方盘点修正）。

验收：更新检查走 Wails updater 或自实现（二选一并记录）；诊断快照字段与现在一致；数据擦除覆盖范围不缩小。

## P1 盘点带回的修正（已生效）

来源 `plans/inventory-ipc.md`。实测 69 个 channel / 65 个 preload 方法 / 14 条能力缺口。

### 行号基准

台账与源码行号以**当前磁盘文件**为准。工作区已剥离注释与测试，与 `git show HEAD:…` 对照必然错位。

### 不迁移的通道与方法

`inventory-ipc.md` 第 5 节 A3 列出的 11 个 preload 方法在 `frontend-vue/src` 零调用，
`device.ts` 接口里也没声明：`shellGraphics`、`shellProcessMemory`、`getGlobalShortcuts`、
`setGlobalShortcut`、`pickDocument`、`getDeviceBridgeStatus`、`listProjectRoots`、
`grantProjectRoot`、`revokeProjectRoot`、`getModelConfig`、`saveModelConfig`。

P2 不为它们写 Go 实现。P5 直接删。

### 现有实现里的缺陷，迁移时不复现

| 编号 | 事实 | 处置 |
|---|---|---|
| A1 | `desktop:reset-two-factor` 的注册被嵌在 `disable-two-factor` 的处理函数体内，启动时未注册；重复调用还会重复注册抛错 | 按 preload 暴露面重建，不给它单独通道 |
| A2 | `ipc-guard.cjs` 白名单 40 条 vs 实际注册 62 条，16 条主窗口真实会调的通道按现行代码会被 `forbidden` 拦掉 | Go 侧不做白名单：Service 绑定本身就是能力边界，安全由接口面决定，不靠字符串表 |
| A5 | `voice-*` 注册位置错位在 `registerBrowserViewIpc()` 内 | 归 2a，按语义分组 |
| A6 | error 页登记 2 条能力但 `error.html` 全文无 bridge 引用 | 不迁 |

A4（`inference-proxy.cjs` 死模块）已在上方 2f 表处理。

### 决定工期的四条缺口

`G5`（`WebContentsView` 子视图）、`G6`（对非本窗口 webview 执行 JS）、
`G8`（session partition + `webRequest` 拦截）、`G11`（`senderFrame` 身份 + 逐窗口能力表）
在 Wails v3.1.0 中没有等价物。它们分别落在 2e 与 2a，是这两组的真实难点。

处置：先在组内做能力探测与替代方案验证，不预留架构改动。若某条最终无法等价，
记入缺口表并在该组验收里降级为「可接受差异」，逐条与产品确认，不偷偷绕过。

其余 10 条（`ExecJS`、`GlobalShortcutManager`、`Clipboard`、`SystemTray`、`OnWindowEvent`、
`pkg/updater` 等）已实测 Wails v3.1.0 有等价物，不造垫片。

## 组完成后的统一验收

1. 该组 `Service` 已注册进 `application.Options.Services`
2. `inventory-ipc.md` 中该组条目全部勾选
3. `go build ./...` 与 `go vet ./...` 通过
4. 组内不出现 `//go:build ignore` 或临时开关
5. 该组对应的 .cjs 文件**不删除**，留到 P5 统一删

## 回滚

按组回滚：`git checkout <组首次提交>~ -- internal/shell/<组名>/`，Services 注册行单独回退。
