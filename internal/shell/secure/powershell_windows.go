//go:build windows

// powershell_windows.go 收拢「起一个 powershell.exe 子进程」这件事。
//
// 源实现有两处 PowerShell 用法，都被逐条搬过来：
//   - windows-hello.cjs：-Command <script>，超时 70s，只读 stdout 里的 Key=Value
//   - account-verify.cjs：-EncodedCommand <base64 utf16le>，密码走 stdin，30s
//
// PowerShell 里没有任何凭据常量被写进命令行：密码只走 stdin，避免出现在进程列表。
package secure

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// findScriptValue 从脚本 stdout 里取 `<key>=<value>` 那一行。
// 找不到返回 ("", false)——源实现同样是「没这一行就是 null」，不是错误。
func findScriptValue(stdout, key string) (string, bool) {
	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, key+"=") {
			return strings.TrimPrefix(trimmed, key+"="), true
		}
	}
	return "", false
}

// runPowerShell 执行 powershell.exe。env 为 nil 时继承父进程环境。
func runPowerShell(args []string, stdin string, timeout time.Duration, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// #nosec G204 —— 参数是本包内的常量脚本，不含外部输入拼接。
	cmd := execwin.Hide(exec.CommandContext(ctx, "powershell.exe", args...))
	if env != nil {
		cmd.Env = env
	} else {
		cmd.Env = os.Environ()
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := stdout.String()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil && strings.TrimSpace(out) == "" {
		return out, err
	}
	return out, nil
}

// runHelloScript 对应 windows-hello.cjs runPowerShell：-Command + 取 Key=Value。
func runHelloScript(script, key string) (string, error) {
	out, err := runPowerShell(
		[]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script},
		"",
		70*time.Second,
		nil,
	)
	if err != nil {
		return "", err
	}
	value, _ := findScriptValue(out, key)
	return value, nil
}

// runEncodedPowerShell 对应 account-verify.cjs runVerify 的启动部分：
// 脚本以 base64(utf16le) 传入，密码从 stdin 读。
func runEncodedPowerShell(script, stdin string, timeout time.Duration, env []string) (string, error) {
	return runPowerShell(
		[]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-EncodedCommand", encodePowerShellCommand(script)},
		stdin,
		timeout,
		env,
	)
}

// encodePowerShellCommand 复刻 `Buffer.from(script,'utf16le').toString('base64')`。
func encodePowerShellCommand(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		// #nosec G115 —— 有意拆分 UTF-16 code unit 的低/高 8 位。
		buf = append(buf, byte(unit), byte(unit>>8))
	}
	return base64.StdEncoding.EncodeToString(buf)
}
