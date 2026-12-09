package bridge

// entries.go 是 69 条通道的唯一真源（inventory-ipc.md 第 1 节 #1-#69，顺序与编号一致）。
//
// 读法：
//   - Service / Method 留空的条目，其目标来自对应组的 ChannelMap()（2a/2d/2e 的
//     35 条），build 会把它补进 Entry 并核对两边的说法；
//   - 其余 34 条（2b/2c/2f）由本文件显式声明，因为那三组没有导出 ChannelMap()；
//   - Dir=Event 的 7 条只有事件名：Go 侧用 application.Event.Emit 发，前端用
//     runtime 的 Events.On 订阅，事件名与通道名逐字相同。

// 2a 组（22 条）。
const (
	channelWindowMinimize       = "desktop:window-minimize"
	channelWindowToggleMaximize = "desktop:window-toggle-maximize"
	channelWindowClose          = "desktop:window-close"
	channelWindowGetState       = "desktop:window-get-state"
	channelRestart              = "desktop:restart"
	channelOpenSetup            = "desktop:open-setup"
	channelAppInfo              = "desktop:get-app-info"
	channelCopyText             = "desktop:copy-text"
	channelPickDocument         = "desktop:pick-document"
	channelPickDirectory        = "desktop:pick-directory"
	channelTrayUnread           = "desktop:tray-unread"
	channelNotifyNative         = "desktop:notify-native"
	channelGetGlobalShortcuts   = "desktop:get-global-shortcuts"
	channelSetGlobalShortcut    = "desktop:set-global-shortcut"
	channelQuickAskSubmit       = "desktop:quick-ask-submit"
	channelQuickAskCancel       = "desktop:quick-ask-cancel"
	channelQuickAsk             = "desktop:quick-ask"
	channelQuickAskText         = "desktop:quick-ask-text"
	channelQuickAskReset        = "desktop:quick-ask-reset"
	channelVoiceStatus          = "desktop:voice-status"
	channelVoiceListen          = "desktop:voice-listen"
	channelWindowState          = "desktop:window-state"
)

// 2b 组（10 条）。
const (
	channelRuntimeCancel         = "desktop:runtime-cancel"
	channelRuntimeMirror         = "desktop:runtime-mirror"
	channelRuntimeStage          = "desktop:runtime-stage"
	channelRestartLocalBackend   = "desktop:restart-local-backend"
	channelRestartComponent      = "desktop:restart-component"
	channelGetEngineEnvSettings  = "desktop:get-engine-env-settings"
	channelSaveEngineEnvSettings = "desktop:save-engine-env-settings"
	channelMountDepsStatus       = "desktop:mount-deps-status"
	channelInstallMountDep       = "desktop:install-mount-dep"
	channelEngineCrash           = "desktop:engine-crash"
)

// 2c 组（15 条）。
const (
	channelGetToken             = "desktop:get-token"
	channelSaveToken            = "desktop:save-token"
	channelClearToken           = "desktop:clear-token"
	channelVerifyLockPassword   = "desktop:verify-lock-password"
	channelGetTwoFactorStatus   = "desktop:get-two-factor-status"
	channelBeginTwoFactor       = "desktop:begin-two-factor"
	channelConfirmTwoFactor     = "desktop:confirm-two-factor"
	channelDisableTwoFactor     = "desktop:disable-two-factor"
	channelResetTwoFactor       = "desktop:reset-two-factor"
	channelRegenerateRecovery   = "desktop:regenerate-recovery-codes"
	channelGetHelloAvailability = "desktop:get-hello-availability"
	channelGetModelConfig       = "desktop:get-model-config"
	channelSaveModelConfig      = "desktop:save-model-config"
	channelSetMode              = "desktop:set-mode"
	channelAutoLock             = "desktop:auto-lock"
)

// 2d 组（7 条）。
const (
	channelGetDeviceID      = "desktop:get-device-id"
	channelDeviceBridgeStat = "desktop:get-device-bridge-status"
	channelGetOSAccount     = "desktop:get-os-account"
	channelOpenPath         = "desktop:open-path"
	channelProjectRoots     = "desktop:project-roots"
	channelGrantRoot        = "desktop:grant-project-root"
	channelRevokeRoot       = "desktop:revoke-project-root"
)

// 2e 组（6 条）。
const (
	channelBrowserViewAttach  = "desktop:browser-view-attach"
	channelBrowserViewBounds  = "desktop:browser-view-set-bounds"
	channelBrowserViewVisible = "desktop:browser-view-set-visible"
	channelBrowserViewPolicy  = "desktop:browser-view-network-policy"
	channelBrowserViewDetach  = "desktop:browser-view-detach"
	channelBrowserViewStatus  = "desktop:browser-view-status"
)

// 2f 组（9 条）。
const (
	channelTestAPIURL         = "desktop:test-api-url"
	channelSetAPIURL          = "desktop:set-api-url"
	channelGetDeviceSettings  = "desktop:get-device-settings"
	channelShellGraphics      = "desktop:shell-graphics"
	channelShellProcessMemory = "desktop:shell-process-memory"
	channelWipeLocalData      = "desktop:wipe-local-data"
	channelCheckUpdate        = "desktop:check-update"
	channelInstallUpdate      = "desktop:install-update"
	channelUpdateStatus       = "desktop:update-status"
)

// entries 返回全表。Path 就是 preload 暴露的方法名（preload.cjs / quick-ask-preload.cjs），
// 因此前端调用面零改动。
func entries() []Entry {
	return []Entry{
		// ── #1-#22 2a 窗口生命周期 ──────────────────────────────────────────
		{Channel: channelWindowMinimize, Path: "titleBar.minimize", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelWindowToggleMaximize, Path: "titleBar.toggleMaximize", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelWindowClose, Path: "titleBar.close", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelWindowGetState, Path: "titleBar.getState", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelWindowState, Path: "titleBar.onStateChange", Dir: Event, Data: EventPayload},
		{Channel: channelRestart, Path: "restart", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelOpenSetup, Path: "openSetup", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelAppInfo, Path: "getAppInfo", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelCopyText, Path: "copyText", Dir: Invoke, Args: ArgsForward},
		{Channel: channelPickDocument, Path: "pickDocument", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelPickDirectory, Path: "pickDirectory", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelTrayUnread, Path: "setTrayUnread", Dir: Invoke, Args: ArgsUnread},
		{Channel: channelNotifyNative, Path: "notifyNative", Dir: Invoke, Args: ArgsForward},
		{Channel: channelGetGlobalShortcuts, Path: "getGlobalShortcuts", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelSetGlobalShortcut, Path: "setGlobalShortcut", Dir: Invoke, Args: ArgsShortcut},
		{Channel: channelQuickAskSubmit, Path: "quickAsk.submit", Dir: Invoke, Args: ArgsQuickAsk},
		{Channel: channelQuickAskCancel, Path: "quickAsk.cancel", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelQuickAsk, Path: "onQuickAsk", Dir: Event, Data: EventIgnore},
		{Channel: channelQuickAskText, Path: "onQuickAskText", Dir: Event, Data: EventText},
		{Channel: channelQuickAskReset, Path: "quickAsk.onReset", Dir: Event, Data: EventIgnore},
		{Channel: channelVoiceStatus, Path: "voiceStatus", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelVoiceListen, Path: "voiceListen", Dir: Invoke, Args: ArgsForward},

		// ── #23-#32 2b 本地栈编排 ───────────────────────────────────────────
		{Channel: channelRuntimeCancel, Path: "cancelRuntimeInstall", Dir: Invoke, Args: ArgsNoArg, Service: svcStack, Method: "CancelRuntimeInstall"},
		{Channel: channelRuntimeMirror, Path: "retryRuntimeInstallWithMirror", Dir: Invoke, Args: ArgsNoArg, Service: svcStack, Method: "RetryRuntimeInstallWithMirror"},
		{Channel: channelRuntimeStage, Path: "onRuntimeInstallStage", Dir: Event, Data: EventPayload},
		{Channel: channelRestartLocalBackend, Path: "restartLocalBackend", Dir: Invoke, Args: ArgsNoArg, Service: svcStack, Method: "RestartLocalBackend"},
		{Channel: channelRestartComponent, Path: "restartComponent", Dir: Invoke, Args: ArgsForward, Service: svcStack, Method: "RestartComponent"},
		{Channel: channelGetEngineEnvSettings, Path: "getEngineEnvSettings", Dir: Invoke, Args: ArgsNoArg, Service: svcStack, Method: "GetEngineEnvSettings"},
		{Channel: channelSaveEngineEnvSettings, Path: "saveEngineEnvSettings", Dir: Invoke, Args: ArgsForward, Service: svcStack, Method: "SaveEngineEnvSettings"},
		{Channel: channelMountDepsStatus, Path: "getMountDepsStatus", Dir: Invoke, Args: ArgsNoArg, Service: svcStack, Method: "MountDepsStatus"},
		{Channel: channelInstallMountDep, Path: "installMountDep", Dir: Invoke, Args: ArgsForward, Service: svcStack, Method: "InstallMountDep"},
		{Channel: channelEngineCrash, Path: "onEngineCrash", Dir: Event, Data: EventPayload},

		// ── #33-#47 2c 安全与凭据 ───────────────────────────────────────────
		{Channel: channelGetToken, Path: "getToken", Dir: Invoke, Args: ArgsNoArg, Service: svcSecureTok, Method: "GetToken"},
		{Channel: channelSaveToken, Path: "saveToken", Dir: Invoke, Args: ArgsForward, Service: svcSecureTok, Method: "SaveToken"},
		{Channel: channelClearToken, Path: "clearToken", Dir: Invoke, Args: ArgsNoArg, Service: svcSecureTok, Method: "ClearToken"},
		{Channel: channelVerifyLockPassword, Path: "verifyLockPassword", Dir: Invoke, Args: ArgsLockVerify, Service: svcSecure2FA, Method: "VerifyLockPassword"},
		{Channel: channelGetTwoFactorStatus, Path: "getTwoFactorStatus", Dir: Invoke, Args: ArgsNoArg, Service: svcSecure2FA, Method: "Status"},
		{Channel: channelBeginTwoFactor, Path: "beginTwoFactor", Dir: Invoke, Args: ArgsNoArg, Service: svcSecure2FA, Method: "Begin"},
		{Channel: channelConfirmTwoFactor, Path: "confirmTwoFactor", Dir: Invoke, Args: ArgsForward, Service: svcSecure2FA, Method: "Confirm"},
		{Channel: channelDisableTwoFactor, Path: "disableTwoFactor", Dir: Invoke, Args: ArgsForward, Service: svcSecure2FA, Method: "Disable"},
		{Channel: channelResetTwoFactor, Path: "resetTwoFactor", Dir: Invoke, Args: ArgsNoArg, Service: svcSecure2FA, Method: "Reset"},
		{Channel: channelRegenerateRecovery, Path: "regenerateRecoveryCodes", Dir: Invoke, Args: ArgsForward, Service: svcSecure2FA, Method: "RegenerateRecoveryCodes"},
		{Channel: channelGetHelloAvailability, Path: "getHelloAvailability", Dir: Invoke, Args: ArgsNoArg, Service: svcSecureHi, Method: "Availability"},
		{Channel: channelGetModelConfig, Path: "getModelConfig", Dir: Invoke, Args: ArgsNoArg, Service: svcSecureCfg, Method: "Get"},
		{Channel: channelSaveModelConfig, Path: "saveModelConfig", Dir: Invoke, Args: ArgsForward, Service: svcSecureCfg, Method: "Save"},
		{Channel: channelSetMode, Path: "setMode", Dir: Invoke, Args: ArgsForward, Service: svcSecureMode, Method: "SetMode"},
		{Channel: channelAutoLock, Path: "onAutoLock", Dir: Event, Data: EventObject},

		// ── #48-#54 2d 设备与文件 ───────────────────────────────────────────
		{Channel: channelGetDeviceID, Path: "getDeviceId", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelDeviceBridgeStat, Path: "getDeviceBridgeStatus", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelGetOSAccount, Path: "getOsAccount", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelOpenPath, Path: "openPath", Dir: Invoke, Args: ArgsForward},
		{Channel: channelProjectRoots, Path: "listProjectRoots", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelGrantRoot, Path: "grantProjectRoot", Dir: Invoke, Args: ArgsForward},
		{Channel: channelRevokeRoot, Path: "revokeProjectRoot", Dir: Invoke, Args: ArgsForward},

		// ── #55-#60 2e 浏览器视图 ───────────────────────────────────────────
		{Channel: channelBrowserViewAttach, Path: "browserView.attach", Dir: Invoke, Args: ArgsForward},
		{Channel: channelBrowserViewBounds, Path: "browserView.setBounds", Dir: Invoke, Args: ArgsForward},
		{Channel: channelBrowserViewVisible, Path: "browserView.setVisible", Dir: Invoke, Args: ArgsForward},
		{Channel: channelBrowserViewPolicy, Path: "browserView.setNetworkPolicy", Dir: Invoke, Args: ArgsForward},
		{Channel: channelBrowserViewDetach, Path: "browserView.detach", Dir: Invoke, Args: ArgsNoArg},
		{Channel: channelBrowserViewStatus, Path: "browserView.status", Dir: Invoke, Args: ArgsNoArg},

		// ── #61-#69 2f 更新与诊断 ───────────────────────────────────────────
		{Channel: channelTestAPIURL, Path: "testApiUrl", Dir: Invoke, Args: ArgsForward, Service: svcOpsConfig, Method: "TestAPIURL"},
		{Channel: channelSetAPIURL, Path: "setApiUrl", Dir: Invoke, Args: ArgsForward, Service: svcOpsConfig, Method: "SetAPIURL"},
		{Channel: channelGetDeviceSettings, Path: "getDeviceSettings", Dir: Invoke, Args: ArgsNoArg, Service: svcOpsConfig, Method: "GetDeviceSettings"},
		{Channel: channelShellGraphics, Path: "shellGraphics", Dir: Invoke, Args: ArgsNoArg, Service: svcOpsDiag, Method: "Graphics"},
		{Channel: channelShellProcessMemory, Path: "shellProcessMemory", Dir: Invoke, Args: ArgsNoArg, Service: svcOpsDiag, Method: "ProcessMemory"},
		{Channel: channelWipeLocalData, Path: "wipeLocalData", Dir: Invoke, Args: ArgsForward, Service: svcOpsWipe, Method: "WipeLocalData"},
		{Channel: channelCheckUpdate, Path: "checkUpdate", Dir: Invoke, Args: ArgsNoArg, Service: svcOpsUpdate, Method: "CheckUpdate"},
		{Channel: channelInstallUpdate, Path: "installUpdate", Dir: Invoke, Args: ArgsNoArg, Service: svcOpsUpdate, Method: "InstallUpdate"},
		{Channel: channelUpdateStatus, Path: "getUpdateStatus", Dir: Invoke, Args: ArgsNoArg, Service: svcOpsUpdate, Method: "UpdateStatus"},
	}
}
