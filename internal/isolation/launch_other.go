//go:build !windows

package isolation

// LaunchRestricted 在非 Windows 上不可用。
//
// 受限启动依赖 Windows 的令牌与桌面 API，其他平台永远走到这里。
// 返回带原因的失败而不是空结构：调用方需要知道「为什么没起来」。
func LaunchRestricted(opts LaunchOptions) LaunchResult {
	return LaunchResult{SpawnError: "isolation: 受限启动仅在 Windows 上可用"}
}
