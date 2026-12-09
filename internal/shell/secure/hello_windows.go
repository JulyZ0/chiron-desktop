//go:build windows

// hello_windows.go 是 windows-hello.cjs 的逐行迁移：同一段 WinRT 脚本、同样的
// `-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command`、同样的 70s 超时，
// 同样的 `Key=Value` 解析。
//
// 为什么继续用 PowerShell 而不是直接调 WinRT：`UserConsentVerifier` 是 WinRT 异步类，
// 纯 Go 无 cgo 需要手搓 COM activation factory（IUserConsentVerifierInterop），
// 属于「造垫片」；本组的定位是等价迁移，先保持与源实现一致的调用方式。
package secure

import "strings"

// winrtAwaitPrelude 对应 windows-hello.cjs WINRT_AWAIT_PRELUDE。
//
// PowerShell 里的反引号（`1）无法放进 Go 的原始字符串，所以按行拼装。
var winrtAwaitPrelude = strings.Join([]string{
	"Add-Type -AssemblyName System.Runtime.WindowsRuntime",
	"$null = [Windows.Security.Credentials.UI.UserConsentVerifier,Windows.Security.Credentials.UI,ContentType=WindowsRuntime]",
	"$gen = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {",
	"  $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and",
	"  $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1'",
	"} | Select-Object -First 1",
	"if (-not $gen) { Write-Output 'Availability=NotSupported'; exit 0 }",
	"function Await-Op($op, [Type]$t) {",
	"  $m = $gen.MakeGenericMethod($t)",
	"  $task = $m.Invoke($null, @($op))",
	"  $task.Wait(60000) | Out-Null",
	"  return $task.Result",
	"}",
}, "\n")

// helloAvailabilityScript 对应 windows-hello.cjs AVAILABILITY_SCRIPT。
func helloAvailabilityScript() string {
	return winrtAwaitPrelude + "\n" +
		"$r = Await-Op ([Windows.Security.Credentials.UI.UserConsentVerifier]::CheckAvailabilityAsync()) " +
		"([Windows.Security.Credentials.UI.UserConsentVerifierAvailability])\n" +
		"Write-Output ('Availability=' + $r)\n"
}

// helloVerificationScript 对应 windows-hello.cjs verificationScript：
// 单引号按 PowerShell 规则双写，避免消息里带引号时被拼进脚本。
func helloVerificationScript(message string) string {
	escaped := strings.ReplaceAll(message, "'", "''")
	return winrtAwaitPrelude + "\n" +
		"$r = Await-Op ([Windows.Security.Credentials.UI.UserConsentVerifier]::RequestVerificationAsync('" +
		escaped + "')) ([Windows.Security.Credentials.UI.UserConsentVerificationResult])\n" +
		"Write-Output ('Verification=' + $r)\n"
}

// winHello 是 helloVerifier 的 Windows 实现。
type winHello struct {
	run func(script, key string) (string, error)
}

func (h winHello) CheckAvailability() (string, error) {
	return h.run(helloAvailabilityScript(), "Availability")
}

func (h winHello) RequestVerification(message string) (string, error) {
	return h.run(helloVerificationScript(message), "Verification")
}

// newHelloVerifier 返回平台默认实现。
func newHelloVerifier() helloVerifier { return winHello{run: runHelloScript} }
