//go:build !windows

package window

// 非 Windows 平台的两条降级路径。
//
// Electron 侧的语音依赖 System.Speech（只有 Windows 有），通知在 Electron 里跨平台；
// 本组按「Windows 优先」处理：语音明确报 unavailable，通知退化为一条日志。

import (
	"log/slog"
)

// VoiceStatusResult 与 Windows 侧同形。
type VoiceStatusResult struct {
	Available bool     `json:"available"`
	Cultures  []string `json:"cultures"`
	Reason    string   `json:"reason"`
}

// VoiceListenOptions 与 Windows 侧同形。
type VoiceListenOptions struct {
	Seconds float64 `json:"seconds"`
}

// VoiceListenResult 与 Windows 侧同形。
type VoiceListenResult struct {
	OK    bool   `json:"ok"`
	Text  string `json:"text"`
	Error string `json:"error"`
}

// voiceStatus 在非 Windows 上恒不可用（原实现同样只支持 Windows）。
func voiceStatus() VoiceStatusResult {
	return VoiceStatusResult{Available: false, Cultures: []string{}, Reason: "unsupported_platform"}
}

// voiceListen 在非 Windows 上恒失败。
func voiceListen(VoiceListenOptions) VoiceListenResult {
	return VoiceListenResult{Error: "unsupported_platform"}
}

// notifyNative 在非 Windows 上只记日志。
func notifyNative(title, body string) {
	slog.Info("原生通知（当前平台未实现，仅记录）", "title", title, "body", body)
}
