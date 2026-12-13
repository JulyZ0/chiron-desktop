// Package appicon 把应用图标嵌进二进制，供 Wails 的运行时图标（窗口 + 任务栏）使用。
//
// 为什么单独一个包：go:embed 只能嵌入**本包目录内**的文件，不能往上跳（
// `//go:embed ../../assets/...` 在编译期就报错）。图标源文件住在 assets/appicon/，
// 于是把 embed 放在同目录的 Go 文件里，仓库里只留一份 PNG、不留副本。
//
// 与安装包/EXE 文件图标的分工：
//   - 这里（appicon.png）→ application.Options.Icon → 窗口标题栏左上角、任务栏、
//     Alt+Tab 的运行时图标。改它需要重新编译，不需要 .syso。
//   - assets/appicon/appicon.ico → `wails3 generate syso` + installer.nsi 的
//     Icon/UninstallIcon → 资源管理器里的 exe 文件图标与安装程序图标。那是构建期
//     资源，见 Taskfile.yml 的 generate:syso。
//
// 两份都从同一份设计稿（assets/chiron-logo-detail.svg）导出，改图时一起换。
package appicon

import _ "embed"

// PNG 是 1024×1024 的运行时图标（Wails 会按需缩放到系统大图标尺寸）。
//
//go:embed appicon.png
var PNG []byte
