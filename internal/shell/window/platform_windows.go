//go:build windows

package window

// Windows 侧的平台能力：语音识别（main.cjs:509-638）与原生通知（main.cjs:2590-2603）。
//
// 两者在 Electron 里都直接落在 Win32/WinRT 上；Wails v3.1.0 的 pkg/application 没有
// 语音与通知 API（inventory-ipc.md 的 G13），这里沿用原实现的思路：起一个
// PowerShell 子进程（System.Speech / WinRT Toast），不新增依赖。

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

const (
	// voiceProbeTimeout 抄自 main.cjs:585 的 20000ms。
	voiceProbeTimeout = 20 * time.Second
	// 语音监听时长的上下界抄自 main.cjs:599。
	minListenSeconds     = 3.0
	maxListenSeconds     = 60.0
	defaultListenSeconds = 15.0
)

// VoiceStatusResult 对应 main.cjs:591 的返回结构。
type VoiceStatusResult struct {
	Available bool     `json:"available"`
	Cultures  []string `json:"cultures"`
	Reason    string   `json:"reason"`
}

// VoiceListenOptions 对应 main.cjs:597 的入参。
type VoiceListenOptions struct {
	Seconds float64 `json:"seconds"`
}

// VoiceListenResult 对应 main.cjs:619-623 的返回结构。
type VoiceListenResult struct {
	OK    bool   `json:"ok"`
	Text  string `json:"text"`
	Error string `json:"error"`
}

// runPowerShell 对应 main.cjs:509-525：UTF-16LE + base64 + -EncodedCommand。
func runPowerShell(script string, timeout time.Duration) (string, error) {
	encoded := base64.StdEncoding.EncodeToString(utf16LE(script))
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encoded)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return "", fmt.Errorf("%s", message)
		}
		return "", err
	}
	return stdout.String(), nil
}

// utf16LE 把脚本编码成 PowerShell 的 -EncodedCommand 需要的字节序。
func utf16LE(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		// #nosec G115 —— 有意拆分 UTF-16 code unit 的低/高 8 位。
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}

// voiceStatus 复刻 main.cjs:577-595。
func voiceStatus() VoiceStatusResult {
	script := strings.Join([]string{
		"Add-Type -AssemblyName System.Speech",
		"$c = @([System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers | ForEach-Object { $_.Culture.Name })",
		`ConvertTo-Json -Compress -InputObject ([pscustomobject]@{ cultures = $c })`,
	}, "; ")

	out, err := runPowerShell(script, voiceProbeTimeout)
	if err != nil {
		return VoiceStatusResult{Available: false, Cultures: []string{}, Reason: strings.TrimSpace(err.Error())}
	}
	var data struct {
		Cultures any `json:"cultures"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &data); err != nil {
		return VoiceStatusResult{Available: false, Cultures: []string{}, Reason: "probe_failed"}
	}
	cultures := normalizeCultures(data.Cultures)
	reason := ""
	if len(cultures) == 0 {
		reason = "no_recognizer"
	}
	return VoiceStatusResult{Available: len(cultures) > 0, Cultures: cultures, Reason: reason}
}

// normalizeCultures 复刻 main.cjs:587-590：单值/数组/空都要能吃。
func normalizeCultures(raw any) []string {
	cultures := []string{}
	add := func(value any) {
		text := strings.TrimSpace(fmt.Sprintf("%v", value))
		if text != "" && text != "<nil>" {
			cultures = append(cultures, text)
		}
	}
	switch value := raw.(type) {
	case nil:
	case []any:
		for _, item := range value {
			add(item)
		}
	default:
		add(value)
	}
	return cultures
}

// voiceListen 复刻 main.cjs:597-627。
func voiceListen(options VoiceListenOptions) VoiceListenResult {
	seconds := options.Seconds
	if seconds < minListenSeconds {
		seconds = defaultListenSeconds
	}
	if seconds > maxListenSeconds {
		seconds = maxListenSeconds
	}
	timeout := time.Duration((seconds+15)*1000) * time.Millisecond
	script := strings.Join([]string{
		"Add-Type -AssemblyName System.Speech",
		"$e = $null",
		`$out = @{ ok = $false; text = ""; error = "engine_failed" }`,
		"try {",
		"  $e = New-Object System.Speech.Recognition.SpeechRecognitionEngine",
		"  $e.SetInputToDefaultAudioDevice()",
		"  $e.InitialSilenceTimeout = [TimeSpan]::FromSeconds(" + strconv.FormatFloat(seconds, 'f', -1, 64) + ")",
		"  $e.BabbleTimeout = [TimeSpan]::FromSeconds(" + strconv.FormatFloat(seconds, 'f', -1, 64) + ")",
		"  $r = $e.Recognize()",
		`  if ($null -eq $r) { $out = @{ ok = $false; text = ""; error = "silence" } }`,
		`  else { $out = @{ ok = $true; text = [string]$r.Text; error = "" } }`,
		`} catch { $out = @{ ok = $false; text = ""; error = [string]$_.Exception.Message } }`,
		"finally { if ($null -ne $e) { try { $e.Dispose() } catch { } } }",
		"ConvertTo-Json -Compress -InputObject $out",
	}, "; ")

	out, err := runPowerShell(script, timeout)
	if err != nil {
		return VoiceListenResult{Error: strings.TrimSpace(err.Error())}
	}
	var data struct {
		OK    bool   `json:"ok"`
		Text  string `json:"text"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &data); err != nil {
		return VoiceListenResult{Error: "listen_failed"}
	}
	return VoiceListenResult{OK: data.OK, Text: data.Text, Error: data.Error}
}

// notifyNative 用 WinRT Toast 发一条系统通知（main.cjs:2596-2599）。
//
// 与 Electron 的差异：Notification 的 click 回调在 WinRT Toast 下拿不到（没有回调通道，
// 托盘菜单仍可唤回主窗），因此这里不接点击事件。见验收「不确定项」。
func notifyNative(title, body string) {
	script := strings.Join([]string{
		"$ErrorActionPreference = 'Stop'",
		"[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType=WindowsRuntime] > $null",
		"[Windows.UI.Notifications.ToastNotification, Windows.UI.Notifications, ContentType=WindowsRuntime] > $null",
		"[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType=WindowsRuntime] > $null",
		"$tpl = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)",
		"$texts = $tpl.GetElementsByTagName('text')",
		"$texts.Item(0).AppendChild($tpl.CreateTextNode(" + psSingleQuoted(title) + ")) > $null",
		"$texts.Item(1).AppendChild($tpl.CreateTextNode(" + psSingleQuoted(body) + ")) > $null",
		"$toast = [Windows.UI.Notifications.ToastNotification]::new($tpl)",
		"[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier(" + psSingleQuoted(appUniqueID) + ").Show($toast)",
	}, "; ")

	go func() {
		if _, err := runPowerShell(script, 10*time.Second); err != nil {
			slog.Warn("原生通知发送失败", "err", err)
		}
	}()
}

// psSingleQuoted 把文本装进 PowerShell 单引号字符串（内部 ' 双写）。
func psSingleQuoted(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
