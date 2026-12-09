# Electron IPC 完整清单（迁移台账）

范围：`frontend-vue/electron/` 下全部 `.cjs`（48 个）+ `frontend-vue/src/` 调用方 + `install/setup/error/quick-ask` 四个页面。

**行号基准**：工作区磁盘上的当前文件。注意这份工作区与 `HEAD` 不同——`git diff --stat` 显示 `frontend-vue/electron/` 已被剥离注释与 `__tests__/`（-18483 行，+13 行），因此本文行号与 `git show HEAD:...` 不一致；重写代码时以本文为准即可，跨版本对照需重取。

**事实基准**：
- 全目录只有 `main.cjs` 注册 IPC：`ipcMain.handle` 59 处、`ipcMain.on` 3 处（`Select-String` 全目录统计，其余 47 个 `.cjs` 均无 `ipcMain` 引用）。
- `webContents.send` 共 7 处，全部在 `main.cjs`。
- `contextBridge.exposeInMainWorld` 共 3 处：`preload.cjs:35`（`chironDesktop`）、`aux-preload.cjs:6`（`chironDesktop`，辅助页窄面）、`quick-ask-preload.cjs:4`（`quickAsk`）。
- 通道名字符串分布在 `shared.cjs:48-66`（`RUNTIME_*`、`AUTO_LOCK_CHANNEL`、`ENGINE_CRASH_CHANNEL`、`QUICK_ASK_CHANNEL`、`QUICK_ASK_TEXT_CHANNEL`、`WINDOW_CHANNELS`）与 `main.cjs:168`（`QUICK_ASK_RESET_CHANNEL`）、`main.cjs:353`（`RUNTIME_STAGE_CHANNEL`）。
- 分组按 `docs/plans/02-shell.md:13-84` 的分组表；`device-browser.cjs` 按要求归 2e（见 `02-shell.md:68`）。

---

## 1. 主表

方向缩写：`R→M/invoke` = renderer 调 `ipcRenderer.invoke` + main `ipcMain.handle`；`R→M/send` = `ipcRenderer.send` + `ipcMain.on`；`M→R/send` = main `webContents.send` + renderer `ipcRenderer.on`。

| # | channel | 方向 | 证据（文件:行） | 承载模块 .cjs | 组 |
|---|---|---|---|---|---|
| 1 | `desktop:window-minimize` | R→M/invoke | main.cjs:707（常量 shared.cjs:61） | main.cjs（内联 `win.minimize()`，main.cjs:699-726） | 2a |
| 2 | `desktop:window-toggle-maximize` | R→M/invoke | main.cjs:712（常量 shared.cjs:62） | main.cjs:700-718 | 2a |
| 3 | `desktop:window-close` | R→M/invoke | main.cjs:720（常量 shared.cjs:63） | main.cjs:720-723 | 2a |
| 4 | `desktop:window-get-state` | R→M/invoke | main.cjs:725（常量 shared.cjs:64） | main.cjs:657 `windowStateOf` | 2a |
| 5 | `desktop:window-state` | M→R/send | main.cjs:668（常量 shared.cjs:65） | main.cjs:665 `attachWindowStateBroadcast` | 2a |
| 6 | `desktop:restart` | R→M/invoke | main.cjs:2789 | main.cjs:1341 `restartNow` | 2a |
| 7 | `desktop:open-setup` | R→M/invoke | main.cjs:2444 | main.cjs:1791 `relaunchIntoSetup` | 2a |
| 8 | `desktop:get-app-info` | R→M/invoke | main.cjs:3072 | main.cjs（内联 `app.getVersion/isPackaged`，3074-3079） | 2a |
| 9 | `desktop:copy-text` | R→M/invoke | main.cjs:2542 | main.cjs:2548 `clipboard.writeText` | 2a |
| 10 | `desktop:pick-document` | R→M/invoke | main.cjs:2849 | main.cjs:2853 `dialog.showOpenDialog` + shared.cjs:91 `pickDocumentResult` | 2a |
| 11 | `desktop:pick-directory` | R→M/invoke | main.cjs:2859 | main.cjs:2866 `dialog.showOpenDialog` + shared.cjs:98 `pickDirectoryResult` | 2a |
| 12 | `desktop:tray-unread` | R→M/send | main.cjs:2580 | tray-badge.cjs（`normalizeUnread`/`trayTooltip`，main.cjs:100、2582-2586）+ main.cjs:311 `createTray` | 2a |
| 13 | `desktop:notify-native` | R→M/send | main.cjs:2590 | main.cjs:2592-2599 `Notification`（内联） | 2a |
| 14 | `desktop:get-global-shortcuts` | R→M/invoke | main.cjs:2517 | global-shortcut.cjs:62（main.cjs:62 require；main.cjs:257 `quickAskShortcutState`） | 2a |
| 15 | `desktop:set-global-shortcut` | R→M/invoke | main.cjs:2522 | global-shortcut.cjs:65 `apply`（main.cjs:2528-2530） | 2a |
| 16 | `desktop:quick-ask-submit` | R→M/invoke | main.cjs:2564 | main.cjs:173 `createQuickAskWindow` + 2571 转发 | 2a |
| 17 | `desktop:quick-ask-cancel` | R→M/send | main.cjs:2575 | main.cjs:204-207（quick-ask 窗口生命周期） | 2a |
| 18 | `desktop:quick-ask` | M→R/send | main.cjs:253 | main.cjs:249 `triggerQuickAsk` | 2a |
| 19 | `desktop:quick-ask-text` | M→R/send | main.cjs:2571 | main.cjs:2564-2573 | 2a |
| 20 | `desktop:quick-ask-reset` | M→R/send | main.cjs:230（常量 main.cjs:168） | main.cjs:214 `showQuickAskWindow` | 2a |
| 21 | `desktop:voice-status` | R→M/invoke | main.cjs:577 | main.cjs:579-595（内部 PowerShell `System.Speech`，main.cjs:509） | 2a※ |
| 22 | `desktop:voice-listen` | R→M/invoke | main.cjs:597 | main.cjs:600-627（同上） | 2a※ |
| 23 | `desktop:runtime-cancel` | R→M/invoke | main.cjs:2418（常量 shared.cjs:48） | main.cjs:1128 `handleRuntimeCancel` → runtime-install.cjs（main.cjs:1494 回调链） | 2b |
| 24 | `desktop:runtime-mirror` | R→M/invoke | main.cjs:2422（常量 shared.cjs:49） | main.cjs:1141 `handleRuntimeMirrorRetry` → runtime-install.cjs | 2b |
| 25 | `desktop:runtime-stage` | M→R/send | main.cjs:1086（常量 main.cjs:353） | main.cjs:1082 `broadcastRuntimeStage` ← runtime-install.cjs 阶段回调（main.cjs:1494） | 2b |
| 26 | `desktop:restart-local-backend` | R→M/invoke | main.cjs:2948 | main.cjs:1168 `stopLocalBackend` / 1480 `startLocalBackendWithProgress` → local-stack.cjs（main.cjs:1182、742） | 2b |
| 27 | `desktop:restart-component` | R→M/invoke | main.cjs:2982 | local-stack.cjs `restartProcess`（main.cjs:2992-2997） | 2b |
| 28 | `desktop:get-engine-env-settings` | R→M/invoke | main.cjs:2605 | engine-env.cjs（main.cjs:53、2611-2612） | 2b |
| 29 | `desktop:save-engine-env-settings` | R→M/invoke | main.cjs:2616 | engine-env.cjs `writeEngineEnvSettings`（main.cjs:2620） | 2b |
| 30 | `desktop:mount-deps-status` | R→M/invoke | main.cjs:2485 | mount-deps.cjs（main.cjs:88、2487） | 2b |
| 31 | `desktop:install-mount-dep` | R→M/invoke | main.cjs:2489 | mount-deps.cjs `install`（main.cjs:2491） | 2b |
| 32 | `desktop:engine-crash` | M→R/send | main.cjs:1425（常量 shared.cjs:53） | main.cjs:1421 `forwardEngineCrash` ← supervisor/local-stack 回调（main.cjs:827 `onSupervisorGiveUp`） | 2b |
| 33 | `desktop:get-token` | R→M/invoke | main.cjs:2450 | token-store.cjs `readTokenResult`（main.cjs:81、2453）+ token-origin.cjs（main.cjs:2452） | 2c |
| 34 | `desktop:save-token` | R→M/invoke | main.cjs:2459 | token-store.cjs `writeToken`（main.cjs:2467）+ sensitive-store-gate.cjs（main.cjs:2462） | 2c |
| 35 | `desktop:clear-token` | R→M/invoke | main.cjs:2471 | token-store.cjs `clearToken`（main.cjs:2473） | 2c |
| 36 | `desktop:verify-lock-password` | R→M/invoke | main.cjs:2633 | account-verify.cjs（main.cjs:2644）+ two-factor.cjs（main.cjs:2659、2675） | 2c |
| 37 | `desktop:get-two-factor-status` | R→M/invoke | main.cjs:2694 | two-factor.cjs `getStatus`（main.cjs:2696） | 2c |
| 38 | `desktop:begin-two-factor` | R→M/invoke | main.cjs:2699 | two-factor.cjs `beginEnrollment`（main.cjs:2708） | 2c |
| 39 | `desktop:confirm-two-factor` | R→M/invoke | main.cjs:2712 | two-factor.cjs `confirmEnrollment`（main.cjs:2718） | 2c |
| 40 | `desktop:disable-two-factor` | R→M/invoke | main.cjs:2729 | two-factor.cjs `disable`（main.cjs:2754）+ account-verify.cjs（main.cjs:2746） | 2c |
| 41 | `desktop:reset-two-factor` | R→M/invoke | main.cjs:2731 | two-factor.cjs `reset`（main.cjs:2733） | 2c |
| 42 | `desktop:regenerate-recovery-codes` | R→M/invoke | main.cjs:2760 | two-factor.cjs `regenerateRecoveryCodes`（main.cjs:2780）+ account-verify.cjs（main.cjs:2769） | 2c |
| 43 | `desktop:get-hello-availability` | R→M/invoke | main.cjs:2795 | windows-hello.cjs `checkAvailability`（main.cjs:2801） | 2c |
| 44 | `desktop:get-model-config` | R→M/invoke | main.cjs:2892 | secrets.cjs（可选 require，main.cjs:2874-2903） | 2c |
| 45 | `desktop:save-model-config` | R→M/invoke | main.cjs:2905 | secrets.cjs（main.cjs:2932）+ sensitive-store-gate.cjs（main.cjs:2907） | 2c |
| 46 | `desktop:set-mode` | R→M/invoke | main.cjs:2785 | mode-switch.cjs `switchMode`（main.cjs:82、1326） | 2c |
| 47 | `desktop:auto-lock` | M→R/send | main.cjs:680（常量 shared.cjs:51） | main.cjs:675 `registerAutoLock` → two-factor.cjs:686 + powerMonitor（main.cjs:694-696） | 2c |
| 48 | `desktop:get-device-id` | R→M/invoke | main.cjs:2477 | device-fs.cjs `createDeviceFSBridge(...).ensureDeviceId`（main.cjs:84、2479） | 2d |
| 49 | `desktop:get-device-bridge-status` | R→M/invoke | main.cjs:2481 | device-fs.cjs `status`（main.cjs:2483） | 2d |
| 50 | `desktop:get-os-account` | R→M/invoke | main.cjs:2628 | data-dir-acl.cjs `currentAccount`（main.cjs:2630） | 2d |
| 51 | `desktop:open-path` | R→M/invoke | main.cjs:3010 | open-path-guard.cjs `authorizeOpenPath`（main.cjs:3016）+ approved-roots.cjs（main.cjs:3020） | 2d |
| 52 | `desktop:project-roots` | R→M/invoke | main.cjs:3045 | approved-roots.cjs `list`（main.cjs:3047） | 2d |
| 53 | `desktop:grant-project-root` | R→M/invoke | main.cjs:3049 | approved-roots.cjs `screenRootCandidate`/`grant`（main.cjs:3053、3058） | 2d |
| 54 | `desktop:revoke-project-root` | R→M/invoke | main.cjs:3064 | approved-roots.cjs `revoke`（main.cjs:3067） | 2d |
| 55 | `desktop:browser-view-attach` | R→M/invoke | main.cjs:538 | browser-view.cjs `attach`（main.cjs:460、541）+ device-fs.cjs `setActiveBrowserView`（main.cjs:542） | 2e |
| 56 | `desktop:browser-view-set-bounds` | R→M/invoke | main.cjs:547 | browser-view.cjs:171 `setBounds`（main.cjs:550） | 2e |
| 57 | `desktop:browser-view-set-visible` | R→M/invoke | main.cjs:553 | browser-view.cjs:41 `shouldShowView` / :178 `setVisible`（main.cjs:557-562） | 2e |
| 58 | `desktop:browser-view-network-policy` | R→M/invoke | main.cjs:565 | browser-view.cjs:227 `setNetworkPolicy`（main.cjs:529-531） | 2e |
| 59 | `desktop:browser-view-detach` | R→M/invoke | main.cjs:571 | browser-view.cjs:188 `detach`（main.cjs:574） | 2e |
| 60 | `desktop:browser-view-status` | R→M/invoke | main.cjs:629 | browser-view.cjs:239 `webContentsId` / :244 `currentUrl`（main.cjs:634-635） | 2e |
| 61 | `desktop:test-api-url` | R→M/invoke | main.cjs:2409 | config.cjs `probe`（main.cjs:38、2411）+ api-url-policy.cjs（config.cjs:3） | 2f |
| 62 | `desktop:set-api-url` | R→M/invoke | main.cjs:2426 | config.cjs `saveApiUrl`（main.cjs:2429）+ token-origin.cjs（main.cjs:2431）+ mode-switch.cjs（main.cjs:2440） | 2f※ |
| 63 | `desktop:get-device-settings` | R→M/invoke | main.cjs:2494 | config.cjs `readRuntimeDeviceSettings`（main.cjs:30、2496） | 2f |
| 64 | `desktop:shell-graphics` | R→M/invoke | main.cjs:2499 | shell-diagnostics.cjs `graphicsReport`（main.cjs:2501） | 2f |
| 65 | `desktop:shell-process-memory` | R→M/invoke | main.cjs:2508 | shell-diagnostics.cjs `processMemoryRows`（main.cjs:2511） | 2f |
| 66 | `desktop:wipe-local-data` | R→M/invoke | main.cjs:2809 | wipe-data.cjs `wipeLocalData`/`relaunchAfterWipe`（main.cjs:2828、2836） | 2f |
| 67 | `desktop:check-update` | R→M/invoke | main.cjs:3081 | main.cjs:1968 `checkAppUpdate` + update-check.cjs（main.cjs:89-95） | 2f |
| 68 | `desktop:install-update` | R→M/invoke | main.cjs:3085 | main.cjs:2212 `startUpdateInstall` + update-manifest.cjs `gateInstallerLaunch`（main.cjs:96-99） | 2f |
| 69 | `desktop:update-status` | R→M/invoke | main.cjs:3089 | main.cjs:2002 `updateJobSnapshot` + update-manifest.cjs | 2f |

※ 跨组说明（主承载组已在表内，迁移时需知会相邻组）：
- #21/#22 `voice-*`：`02-shell.md:13-84` 无对应行，实现内联在 `main.cjs:527-638`（`registerBrowserViewIpc` 内部），按 main.cjs 归 2a；语义上不属于浏览器视图。
- #62 `set-api-url`：跨 2f（config.cjs）+ 2c（token-origin.cjs、mode-switch.cjs）三处，主承载取 `config.cjs`。
- #40/#41：`disable-two-factor` 与 `reset-two-factor` 的注册位置互相嵌套，见第 5 节异常 A1。

**channel 总数：69**（R→M 62 = invoke 59 + send 3；M→R 7）。

---

## 2. 分组合计

| 组 | 内容 | R→M | M→R | 小计 |
|---|---|---|---|---|
| 2a 窗口生命周期 | 窗口控制、托盘、快捷键、通知、快捷提问、剪贴板、原生对话框、voice | 18 | 4 | **22** |
| 2b 本地栈编排 | runtime 安装/取消/镜像、后端重启、组件重启、engine env、mount deps、engine crash | 8 | 2 | **10** |
| 2c 安全与凭据 | token、2FA、Hello、模型密钥、模式切换、auto-lock | 14 | 1 | **15** |
| 2d 设备与文件 | device id/bridge、OS 账户、open-path、项目根授权 | 7 | 0 | **7** |
| 2e 浏览器视图 | browser-view 六个原语（`device-browser.cjs` 亦归此组） | 6 | 0 | **6** |
| 2f 更新与诊断 | API 地址、诊断、擦除、更新三连 | 9 | 0 | **9** |
| 合计 | | 62 | 7 | **69** |

按来源文件的行数权重（`02-shell.md` 的规模估计）与通道数量并不一致：2b 只有 10 条通道但背 `local-stack.cjs`(61KB)+`runtime-install.cjs`(29KB)；2a 22 条通道里有 15 条是 main.cjs 内联逻辑，Go 侧应直接写在 window service 里，不要单独造模块。

---

## 3. preload 暴露的方法面

### 3.1 `preload.cjs` → `window.chironDesktop`（主窗口 + install 窗口，main.cjs:1056、1650）

共 65 个方法（63 个顶层 + `titleBar` 5 个 + `browserView` 6 个）。`titleBar.mode`（preload.cjs:170）是值不是方法，来源 `--chiron-titlebar=` 参数（preload.cjs:31-33）。

| 方法名 | 签名 | 对应 channel | preload 行 |
|---|---|---|---|
| `getDeviceSettings` | `() => Promise<DeviceSettings>` | `desktop:get-device-settings` | 47 |
| `shellGraphics` | `() => Promise<GraphicsReport>` | `desktop:shell-graphics` | 49 |
| `shellProcessMemory` | `() => Promise<{ok,rows,reason}>` | `desktop:shell-process-memory` | 50 |
| `getGlobalShortcuts` | `() => Promise<{binding,status,error}>` | `desktop:get-global-shortcuts` | 52 |
| `setGlobalShortcut` | `(binding?: string) => Promise<{binding,status,error}>` | `desktop:set-global-shortcut` | 53-56 |
| `getOsAccount` | `() => Promise<string>` | `desktop:get-os-account` | 58 |
| `verifyLockPassword` | `(payload: string \| {password,token}) => Promise<LockVerifyResult>` | `desktop:verify-lock-password` | 59-65 |
| `getTwoFactorStatus` | `() => Promise<{ok,status}>` | `desktop:get-two-factor-status` | 66 |
| `onQuickAsk` | `(cb: () => void) => () => void`（订阅） | `desktop:quick-ask` | 67-72 |
| `onQuickAskText` | `(cb: (text: string) => void) => () => void`（订阅） | `desktop:quick-ask-text` | 73-81 |
| `setTrayUnread` | `(count: number) => void`（send） | `desktop:tray-unread` | 82-85 |
| `notifyNative` | `(payload: {title,body}) => void`（send，两者皆空则不发） | `desktop:notify-native` | 86-91 |
| `onAutoLock` | `(cb: (p:{reason?}) => void) => () => void`（订阅） | `desktop:auto-lock` | 92-97 |
| `voiceStatus` | `() => Promise<{available,cultures,reason}>` | `desktop:voice-status` | 98 |
| `voiceListen` | `(options?: {seconds?: number}) => Promise<{ok,text,error}>` | `desktop:voice-listen` | 99 |
| `beginTwoFactor` | `() => Promise<{ok,secret,otpauth}>` | `desktop:begin-two-factor` | 100 |
| `confirmTwoFactor` | `(token: string) => Promise<{ok,recoveryCodes}>` | `desktop:confirm-two-factor` | 101 |
| `disableTwoFactor` | `(password: string) => Promise<{ok}>` | `desktop:disable-two-factor` | 102-103 |
| `regenerateRecoveryCodes` | `(password: string) => Promise<{ok,recoveryCodes}>` | `desktop:regenerate-recovery-codes` | 104-105 |
| `setMode` | `(mode: 'local'\|'cloud', opts?: {deleteLocalData?}) => Promise<any>` | `desktop:set-mode` | 106 |
| `restart` | `() => Promise<true>` | `desktop:restart` | 107 |
| `wipeLocalData` | `(password?: string) => Promise<WipeLocalDataResult>` | `desktop:wipe-local-data` | 108 |
| `getHelloAvailability` | `() => Promise<{available,availability}>` | `desktop:get-hello-availability` | 109 |
| `openSetup` | `() => Promise<true>` | `desktop:open-setup` | 110 |
| `testApiUrl` | `(url: string) => Promise<unknown>` | `desktop:test-api-url` | 112 |
| `setApiUrl` | `(url: string, options?: {allowInsecure?}) => Promise<true>` | `desktop:set-api-url` | 113 |
| `getToken` | `() => Promise<string>` | `desktop:get-token` | 114 |
| `saveToken` | `(token: string) => Promise<boolean>` | `desktop:save-token` | 115 |
| `clearToken` | `() => Promise<boolean>` | `desktop:clear-token` | 116 |
| `pickDocument` | `() => Promise<{path,name} \| null>` | `desktop:pick-document` | 118 |
| `pickDirectory` | `() => Promise<{path,name} \| null>` | `desktop:pick-directory` | 120 |
| `getDeviceId` | `() => Promise<string \| null>` | `desktop:get-device-id` | 122 |
| `getDeviceBridgeStatus` | `() => Promise<object \| null>` | `desktop:get-device-bridge-status` | 123 |
| `getMountDepsStatus` | `() => Promise<MountDepsStatus \| null>` | `desktop:mount-deps-status` | 124 |
| `installMountDep` | `(name: string) => Promise<MountDepInstallResult>` | `desktop:install-mount-dep` | 125 |
| `openPath` | `(payload: {path,reveal?,root?}) => Promise<OpenPathResult>` | `desktop:open-path` | 127 |
| `listProjectRoots` | `() => Promise<{roots: string[]}>` | `desktop:project-roots` | 129 |
| `grantProjectRoot` | `(root: string) => Promise<{ok,root}>` | `desktop:grant-project-root` | 130 |
| `revokeProjectRoot` | `(root: string) => Promise<{ok,roots}>` | `desktop:revoke-project-root` | 131 |
| `getModelConfig` | `() => Promise<{ok,config}>` | `desktop:get-model-config` | 133 |
| `saveModelConfig` | `(config: object) => Promise<{ok,config}>` | `desktop:save-model-config` | 134 |
| `restartLocalBackend` | `() => Promise<{ok,baseUrl,reloading}>` | `desktop:restart-local-backend` | 135 |
| `restartComponent` | `(name: string) => Promise<{ok}>` | `desktop:restart-component` | 137 |
| `getEngineEnvSettings` | `() => Promise<EngineEnvSettingsResult>` | `desktop:get-engine-env-settings` | 139 |
| `saveEngineEnvSettings` | `(toggles: Record<string,boolean>) => Promise<EngineEnvSaveResult>` | `desktop:save-engine-env-settings` | 140-141 |
| `getAppInfo` | `() => Promise<{version,electron,chrome,packaged}>` | `desktop:get-app-info` | 143 |
| `checkUpdate` | `() => Promise<UpdateCheckResult>` | `desktop:check-update` | 144 |
| `installUpdate` | `() => Promise<UpdateInstallResult>` | `desktop:install-update` | 145 |
| `getUpdateStatus` | `() => Promise<UpdateJobStatus>` | `desktop:update-status` | 146 |
| `copyText` | `(text: string) => Promise<{ok,reason?}>` | `desktop:copy-text` | 148 |
| `onRuntimeInstallStage` | `(cb: (info) => void) => () => void`（订阅） | `desktop:runtime-stage` | 151-156 |
| `onEngineCrash` | `(cb: (info) => void) => () => void`（订阅） | `desktop:engine-crash` | 158-163 |
| `cancelRuntimeInstall` | `() => Promise<{ok,reason?}>` | `desktop:runtime-cancel` | 165 |
| `retryRuntimeInstallWithMirror` | `() => Promise<{ok,mirror?}>` | `desktop:runtime-mirror` | 167 |
| `titleBar.minimize` | `() => Promise<true>` | `desktop:window-minimize` | 171 |
| `titleBar.toggleMaximize` | `() => Promise<WindowState>` | `desktop:window-toggle-maximize` | 172 |
| `titleBar.close` | `() => Promise<true>` | `desktop:window-close` | 173 |
| `titleBar.getState` | `() => Promise<WindowState>` | `desktop:window-get-state` | 174 |
| `titleBar.onStateChange` | `(cb: (s:WindowState) => void) => () => void`（订阅） | `desktop:window-state` | 175-180 |
| `browserView.attach` | `(rect) => Promise<{attached,webContentsId}>` | `desktop:browser-view-attach` | 184 |
| `browserView.setBounds` | `(rect) => Promise<boolean>` | `desktop:browser-view-set-bounds` | 185 |
| `browserView.setVisible` | `(visible: boolean) => Promise<boolean>` | `desktop:browser-view-set-visible` | 186 |
| `browserView.detach` | `() => Promise<boolean>` | `desktop:browser-view-detach` | 187 |
| `browserView.setNetworkPolicy` | `(policy: string) => Promise<boolean>` | `desktop:browser-view-network-policy` | 188-189 |
| `browserView.status` | `() => Promise<{attached,webContentsId,url}>` | `desktop:browser-view-status` | 190 |

非方法的同步常量（`preload.cjs:36-45`，由 `process.argv` 解析，见 3.4）：`platform`、`versions.electron`、`versions.chrome`、`apiUrl`、`mode`、`allowInsecure`、`deviceToken`、`isDesktop`。

### 3.2 `aux-preload.cjs` → `window.chironDesktop`（setup/error 窗口，main.cjs:1650）

共 6 个方法，全部复用 3.1 的通道（窄面）：`getAppInfo`(`desktop:get-app-info`, aux-preload.cjs:9)、`getDeviceSettings`(:10)、`setApiUrl`(:11)、`setMode`(:12)、`testApiUrl`(:13)、`restart`(:14)；另加常量 `isDesktop`/`auxPage`(:7-8)。

### 3.3 `quick-ask-preload.cjs` → `window.quickAsk`（迷你输入框窗口，main.cjs:189）

| 方法名 | 签名 | 对应 channel | 行 |
|---|---|---|---|
| `submit` | `(text: string) => Promise<{ok,reason?}>` | `desktop:quick-ask-submit` | 5 |
| `cancel` | `() => void`（send） | `desktop:quick-ask-cancel` | 6 |
| `onReset` | `(cb: () => void) => () => void`（订阅） | `desktop:quick-ask-reset` | 7-12 |

### 3.4 未由 preload 覆盖的通道与暴露缺口

- `desktop:reset-two-factor`：**没有任何 preload 方法**（前端无法调用），但 `ipc-guard.cjs:65` 把它登记进了 main 能力集。见异常 A1/A2。
- `desktop:quick-ask-submit` / `-cancel` / `-reset` 只由 `quick-ask-preload.cjs` 暴露，主窗口 preload 不含。
- renderer 侧启动常量不是 IPC，但同样需要迁移（`preload.cjs:7-33` 解析 `--chiron-api-url=`/`--chiron-mode=`/`--chiron-allow-insecure=`/`--chiron-device-token=`/`--chiron-titlebar=`，由 `main.cjs:1616-1623`、`:1061` 注入）。

---

## 4. Wails v3.1.0 能力缺口

判定口径：只有「Electron 侧确有使用（给出文件:行）」且「`github.com/wailsapp/wails/v3@v3.1.0` 的 `pkg/application` 里没有等价公开 API」才计入缺口；Wails 已有的（托盘 Label/Tooltip/Menu、全局快捷键、剪贴板、文件/目录对话框、窗口事件、单实例、updater 包）不列。

证据分两列：左列是本仓库的 Electron 用法，右列是 Wails v3.1.0 现状（模块缓存路径相对 `$GOMODCACHE/github.com/wailsapp/wails/v3@v3.1.0/`）。

### G1 请求-响应式 channel IPC（65 条 invoke）
- Electron：`main.cjs:538-3089` 的 59 个 `ipcMain.handle` + `preload.cjs:47-190` 的 65 个 `ipcRenderer.invoke`。
- Wails：只有 Bindings 方法调用（`pkg/application/messageprocessor_call.go`）与 Events，没有 channel 名/句柄概念。→ Go 侧要把 69 个 channel 名映射成 service 方法名，且**默认错误语义从 "throw" 变成返回值**（`assertTrustedSender` 抛 `forbidden` 的行为要在 RPC 层重建）。

### G2 按窗口定向的下行事件
- Electron：`webContents.send` 7 处，其中 3 处只发给特定窗口（`main.cjs:230` quick-ask 窗、`1086` install 窗、`2571` 主窗）。
- Wails：`EventManager.Emit` 是进程级广播（`pkg/application/event_manager.go:31`），单窗口派发靠 `DispatchWailsEvent`+`x-wails-window-id` 头（`pkg/application/application.go:339-358`）。→ 广播 + 前端按来源过滤即可，但 `desktop:quick-ask-text`/`desktop:runtime-stage` 这类"只给某个窗口"的语义要显式重建。

### G3 preload 脚本与 `contextBridge` 全局对象
- Electron：`preload.cjs:35`、`aux-preload.cjs:6`、`quick-ask-preload.cjs:4` 各建一个全局（`chironDesktop`/`quickAsk`），另有 `main.cjs:1648-1651`、`:189` 的 per-window preload 选择。
- Wails：无 preload 机制，前端直接拿生成的 bindings。→ `window.chironDesktop.*` 的调用点（`frontend-vue/src/stores/device.ts:216-217` 等）必须改造成一层适配对象，否则 408 个前端文件的调用面全要动。

### G4 渲染进程启动参数注入
- Electron：`main.cjs:1616-1623` 组装 `additionalArguments`，`preload.cjs:7-33` 从 `process.argv` 读出 apiUrl/mode/allowInsecure/deviceToken/titleBar。
- Wails：渲染端没有 `process.argv`。→ 这些值要么走 bindings，要么由 Go 在 serve `index.html` 时注入（`application_options.go` 的 Assets/Handler）。

### G5 窗口内嵌第二个 WebView（`WebContentsView` 子视图）
- Electron：`browser-view.cjs:122`（`new WebContentsView`）、`:163`（`contentView.addChildView`）、`:166/:174`（`view.setBounds`）、`:182-183`（`view.setVisible`）、`:192`（`removeChildView`）；装配点 `main.cjs:460-463`。
- Wails：`WebviewWindow` 是一窗口一 WebView，`pkg/application` 内无子视图/多 webview 并列 API。→ **2e 组整体要改设计**（`iframe` + 同源策略、或 WebView2 多实例、或外置浏览器窗口 `pkg/application/browser_window.go:19`）。这是本次迁移最大的一处能力落差。

### G6 对非本窗口 webview 执行 JS
- Electron：`browser-view.cjs:224`（`view.webContents.executeJavaScript`）→ `main.cjs:487` 高亮注入；`device-browser.cjs:144/157/174/185/203/251/260` 设备侧浏览器操作全靠它。
- Wails：`WebviewWindow.ExecJS`（`pkg/application/webview_window.go:701`）只能操作自己的 webview，没有"操作另一个内嵌视图"的入口。→ 与 G5 同源，`device-browser.cjs` 的 7 处 `executeJavaScript` 无落点。

### G7 webContents 句柄与 id 语义
- Electron：`browser-view.cjs:168`、`:241` 返回 `webContents.id`；`main.cjs:634` 透给前端；`ipc-guard.cjs:11`、`:29` 用它做窗口登记与能力校验。
- Wails：只有窗口 `id uint`（`pkg/application/webview_window.go`），无 webContents 概念；`browserView.status` 返回的 `webContentsId` 字段在前端契约里要换含义（`frontend-vue/src/components/chat/BrowserViewPanel.vue:34-35` 读它）。

### G8 session partition + 请求拦截 + 权限处理器
- Electron：`main.cjs:1211`（`session.fromPartition`）、`:1217`（`onHeadersReceived` 注入 CSP 与 `Access-Control-Allow-Origin: null`）、`:1231`/`:1245`（`setPermissionRequestHandler`/`setPermissionCheckHandler`，媒体/剪贴板白名单）、`:1252`（`will-download`）；`browser-view.cjs:135-145`（`onBeforeRequest` 实现 offline 网络策略）。
- Wails：无分区会话，无请求拦截钩子；权限处理只有 Linux cgo 内部实现（`pkg/application/linux_cgo.go:1499`），非公开 API。→ `desktop:browser-view-network-policy` 的 offline 语义、CSP 注入、CORS 改写三件事都要在 Go 的 asset middleware 或代理层重做。

### G9 自定义特权 scheme
- Electron：`main.cjs:47-52`（`protocol.registerSchemesAsPrivileged`）+ `plugin-host.cjs:146,150`（`ses.protocol.handle(SCHEME, ...)`）。
- Wails：有 AssetServer + middleware（`pkg/application/application.go:114`），但没有"注册特权 scheme 并让渲染端按该 scheme fetch"的等价物。→ `plugin://` 的加载路径需改走 asset 路由前缀，插件里写死的 scheme URL 要一并处理。

### G10 导航 / 窗口打开 / 加载完成钩子
- Electron：`browser-view.cjs:147`（`will-navigate` 拦截非 http(s)）、`:153`（`setWindowOpenHandler` deny）；`main.cjs:197`、`:1695`（主窗/问询窗 open handler）、`:198`（`will-navigate`）、`:232-238`（`isLoading`/`did-finish-load` 后才显示并 reset）、`:199-203`（`blur` 自动隐藏）。
- Wails：窗口事件只覆盖 move/resize/focus/minimise/maximise/fullscreen/show/hide 等（`pkg/events/events.go` WindowEventType），没有导航拦截与 window.open 拦截。→ 外链拦截、quick-ask 失焦隐藏（`blur` 无对应事件）需另想。

### G11 基于 senderFrame 的发送方身份与逐窗口能力表
- Electron：`ipc-guard.cjs:9-34`（`senderFrame.parent` 判主框架、URL 白名单、webContents 登记）、`:37-90`（`WINDOW_CAPABILITIES` 4 类窗口），执法点 `main.cjs:438-454`。
- Wails：bindings 不暴露"调用来自哪个 frame/窗口"的判定面，也没有能力表机制。→ 现有 40 条 main 白名单 + 6 条 setup + 2 条 error + 2 条 quickAsk 的语义要在 Go 侧以"窗口 id + 方法名"重建（且当前表已与调用点不一致，见 A2）。

### G12 进程内存明细
- Electron：`main.cjs:2511`（`app.getAppMetrics()`）→ `shell-diagnostics.cjs` 的 `processMemoryRows`。
- Wails：`pkg/application` 无进程指标 API。→ `desktop:shell-process-memory` 需自采（Windows 走 `GetProcessMemoryInfo`/PDH，或直接读 `proc-tree.cjs` 已有逻辑 + 计数器）。

### G13 桌面通知
- Electron：`main.cjs:2590-2599`（`new Notification` + `click` 回调唤起主窗）。
- Wails：`pkg/application` 内没有桌面通知 API（`Notify` 命中项均为单实例/生命周期/移动端 `mobile_features_*.go:92`）。→ `desktop:notify-native` 需走 WinRT Toast 或 `Shell_NotifyIcon` 气泡，点击回调也要自接。

### G14 屏幕光标坐标
- Electron：`main.cjs:220`（`screen.getCursorScreenPoint`）+ `:221`（`getDisplayNearestPoint`）用于把 quick-ask 窗定位到当前显示器。
- Wails：`ScreenManager` 提供屏幕枚举与 `Rect`（`pkg/application/screenmanager.go:21-165`），**没有公开的光标坐标 API**（`getCursorPosition` 只出现在 `environment_linux.go:52` 的 Linux 托盘内部）。→ quick-ask 的"跟随光标所在屏"定位要按平台自实现。

### 不计入缺口的项（已核实 Wails 有等价物，避免重复造垫片）
| Electron 用法 | Wails v3.1.0 对应 |
|---|---|
| `global-shortcut.cjs:57,65`、`main.cjs:3148` | `GlobalShortcutManager.Register/Unregister/UnregisterAll`（`pkg/application/global_shortcut_manager.go:100,186,230`） |
| `main.cjs:2548` `clipboard.writeText` | `Clipboard.SetText`（`pkg/application/clipboard.go:18`） |
| 托盘 label/tooltip/菜单（`tray-badge.cjs`、`main.cjs:311-319`、`:2586-2587`） | `SystemTray.SetLabel/SetTooltip/SetMenu`（`pkg/application/systemtray.go:121,302,267`） |
| `dialog.showOpenDialog`（`main.cjs:2853,2866`） | `OpenFileDialog.CanChooseDirectories/CanChooseFiles`（`pkg/application/dialogs.go:192,239`） |
| `main.cjs:670` 的窗口事件广播 | `OnWindowEvent` + `Common.WindowMaximise` 等（`webview_window.go:981`、`pkg/events/events.go`） |
| 单实例（`main.cjs:2284` `requestSingleInstanceLock`、`:2288` `second-instance`） | `pkg/application/single_instance.go` |
| `update-check.cjs`/`update-manifest.cjs` 的更新链路 | `pkg/updater/`（updater.go / validate.go / helper_windows.go），`02-shell.md:84` 允许二选一 |
| `main.cjs:579-615` 语音识别（PowerShell `System.Speech`） | 与 Electron 无关，纯子进程，直接搬 |

**缺口条数：14**（G1-G14）。其中需要"改设计"而非"改 API"的是 G5、G6、G8、G11 四条——它们决定了 2e 与 2a 的工作量估计。

---

## 5. 异常清单

### A1 `desktop:reset-two-factor` 的注册被嵌进了 `disable-two-factor` 的处理函数体
```
main.cjs:2729  ipcMain.handle('desktop:disable-two-factor', async (event, payload) => {
main.cjs:2731    ipcMain.handle('desktop:reset-two-factor', async event => {   ← 嵌套注册
main.cjs:2736    })
main.cjs:2737    assertTrustedSender(event)      ← 这些是 disable 的本体，位于嵌套注册之后
main.cjs:2758  })
```
后果：启动时 `desktop:reset-two-factor` **从未被注册**；`desktop:disable-two-factor` 第一次被调用时才顺便注册它，而第二次调用 disable 会因重复注册抛错。Go 侧迁移时按"平级两个 handler"重写即可，但 `ipc-guard.cjs:65` 的能力登记与前端 `device.ts` 都没有 reset 的调用点，需要确认这个通道该不该保留。

### A2 能力表与真实调用点不一致（22 条通道不在 main 能力集内）
`ipc-guard.cjs:38-79` 的 `main` 白名单共 40 条；`main.cjs` 注册了 62 条。差集 22 条：
- 16 条是主窗口会真实调用的：`window-minimize`/`-toggle-maximize`/`-close`/`-get-state`（`src/components/shell/TitleBar.vue:7`）、`browser-view-*` 六条（`src/components/chat/BrowserViewPanel.vue:34-35`、`src/views/ChatView.vue:816-817`）、`voice-status`/`voice-listen`（`src/components/chat/ChatInput.vue:108,113`）、`get-app-info`（`src/stores/device.ts:573`）、`get-device-settings`（`device.ts:346`）、`restart`（`device.ts:684`）、`set-mode`（`device.ts:386`）、`test-api-url`（`device.ts:417`）、`set-api-url`。
- 2 条属 install 窗口：`runtime-cancel`/`runtime-mirror`——该窗口**没有**调 `registerTrustedWebContents`（`main.cjs:1046-1074` 对比 `:1661`），`kind` 为空串使能力校验被跳过（`main.cjs:449` 的 `kind &&` 短路），所以只靠 URL 白名单把关。
- 2 条属 quick-ask 窗口：`quick-ask-submit`/`-cancel` 在 `quickAsk` 集合里（`ipc-guard.cjs:89`），正常。
按现行代码，主窗口这些调用会在 `assertTrustedSender` 抛 `forbidden`（`main.cjs:449-452`）。迁移前需确认这是"已上线行为"还是"未完成的守卫改造"——它直接影响 2a/2e 的接口设计顺序。

### A3 preload 暴露但 `frontend-vue/src` 里零调用（11 个方法）
`shellGraphics`、`shellProcessMemory`、`getGlobalShortcuts`、`setGlobalShortcut`、`pickDocument`、`getDeviceBridgeStatus`、`listProjectRoots`、`grantProjectRoot`、`revokeProjectRoot`、`getModelConfig`、`saveModelConfig`（证据：`frontend-vue/src` 全量 grep 0 命中；且 `src/stores/device.ts:17-63` 的 `ChironDesktopHost` 接口根本没有声明它们）。另有 `setApiUrl` 仅被 `setup.html:262` 与 `aux-preload.cjs:11` 使用，Vue 应用不调用。
→ 这 12 条通道在 Go 侧可以先只保证"存在且行为等价"，不进 P2 的首批验收；也可以趁迁移砍掉。砍之前需确认没有别的宿主（如 `desktop-local/`）在用——注意仓库里还有一套旧壳 `desktop-local/`（用 `reasonixHost`，见其 `preload.js:36`、`globalshortcut_live.js:98`），命名完全不同，不构成依赖。

### A4 `inference-proxy.cjs` 是死模块
`02-shell.md:81` 把它列进 2f（395 行），但 `frontend-vue/electron/` 全目录无任何 `require('./inference-proxy.cjs')`（`loadOptionalModule` 只加载 `./local-stack.cjs`、`./components.cjs`、`./secrets.cjs`，见 `main.cjs:742,743,875,889,1004,1151,1182,2875,2992`），也没有任何 IPC 通道指向它。唯一的反向引用是它自己 `require('./secrets.cjs')`（`inference-proxy.cjs:353`）。→ 迁移时先核实是否已被 Go 网关接管；若无入口，2f 的这条目应删除而不是翻译。

### A5 `voice-*` 两条通道的注册位置错位
`desktop:voice-status`/`voice-listen` 注册在 `registerBrowserViewIpc()`（`main.cjs:527-638`）内部，与浏览器视图无关；若将来 `browserViewHost` 相关代码被 2e 整体替换，这两条会跟着消失。

### A6 `error` 窗口的能力登记无人使用
`ipc-guard.cjs:88` 给 error 页登记了 `desktop:get-app-info`、`desktop:restart`，但 `error.html` 里没有任何 `window.chironDesktop` 引用（全文只有 `location.href` 重试，`error.html:98-122`）。→ 2 条能力是空挂。

### A7 `desktop:auto-lock` 在 cloud 模式下永不触发
`main.cjs:677` 与 `:684` 都有 `if (currentMode !== 'local') return`，而前端无条件订阅（`src/stores/device.ts:459-462`）。行为上是设计如此，但 Go 侧不要在 cloud 分支保留半条推送路径。

### A8 `desktop:engine-crash` 只在 supervisor 放弃自愈时发一次
`main.cjs:1419-1433`：`forwardEngineCrash` 由 `notifySupervisorGiveUp`（`:1435`）调用，且 `crashLog` 为空时直接返回。前端 `device.ts:40-42` 声明的 `onEngineCrash` 因此在"单次崩溃但未达上限"时不会收到事件——与 `desktop:engine-crash` 的命名预期有偏差，迁移时注意保持现状（等价优先）。
