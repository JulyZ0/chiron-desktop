//go:build windows

package ops

// shellpath_windows.go 提供 `shell.openPath` 与「WebView2 用户数据目录」的 Windows 实现。
//
// 源实现用 Electron 的 shell.openPath 把已校验的安装包交给系统外壳（main.cjs:2099）。
// Wails v3.1.0 的 pkg/application 里没有 openPath（只有文件/目录选择对话框），
// 因此这里走 ShellExecuteW：与资源管理器双击同一路径，不经过 cmd、不做字符串拼接，
// 安装包路径永远作为单个参数传入。

import "golang.org/x/sys/windows"

// shellOpen 用系统关联程序打开文件；返回 nil 表示外壳已接手。
func shellOpen(path string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// ShellExecuteW 失败时返回的错误码 <= 32；x/sys 已把它折成 error。
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

// defaultWebviewDataPath 返回 WebView2 的用户数据目录。
//
// 由 application.Options.Windows.WebviewUserDataPath 决定（wails 把它写进
// chromium.DataPath，见 webview_window_windows.go:2607）。P1 的 main.go 没设它，
// 所以这里退回 WebView2 的默认位置「<exe 完整路径>.WebView2」，并且
// **只在目录确实存在时才返回**——猜错路径就等于删错目录。
func defaultWebviewDataPath() string {
	if app := lazyApplication(); app != nil {
		if configured := app.Config().Windows.WebviewUserDataPath; configured != "" {
			return configured
		}
	}
	executable, err := selfExecutable()
	if err != nil || executable == "" {
		return ""
	}
	candidate := executable + ".WebView2"
	if isDir(candidate) {
		return candidate
	}
	return ""
}
