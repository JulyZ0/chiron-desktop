//go:build !windows

// powershell_other.go：Windows Hello 与 Windows 账户口令校验都依赖 powershell.exe，
// 非 Windows 平台没有等价物，这里给出「明确不支持」而不是静默成功。
package secure

import (
	"errors"
	"time"
)

// errWindowsOnly 表示该能力在当前平台不可用。
var errWindowsOnly = errors.New("secure: 该能力仅 Windows 提供")

func findScriptValue(string, string) (string, bool) { return "", false }

func runPowerShell([]string, string, time.Duration, []string) (string, error) {
	return "", errWindowsOnly
}

func runHelloScript(string, string) (string, error) { return "", errWindowsOnly }

func runEncodedPowerShell(string, string, time.Duration, []string) (string, error) {
	return "", errWindowsOnly
}

func encodePowerShellCommand(script string) string { return "" }
