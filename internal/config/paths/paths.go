// Package paths 集中管理 Chiron 的文件系统布局。
//
// 放在这里的唯一理由：路径此前散落在各服务里，且**派生关系**（谁在谁下面）
// 只存在于注释中。一处写错就会把数据建到错误位置——本会话就发生过两次
// （capabilities 建到了当前工作目录、以及少了一层 local）。
//
// 约定：
//   - 所有字段都是**绝对路径**（Default 基于传入的 userDataDir 推导）。
//   - 派生字段由 Default 一次算好；独立字段（用户显式覆盖）可以被 Apply 改。
//   - 本包只依赖标准库，不 import 任何内部包，避免循环依赖。
package paths

import (
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/config/brand"
)

// DefaultUserDataDirName 是 %APPDATA% 下的目录名。
//
// 注意它同时是**品牌名**：改名会影响已有用户的升级（旧数据目录不会被识别）。
// 提取到 brand 组是后续阶段的工作，这里先固定为唯一定义点。
const DefaultUserDataDirName = brand.UserDataDirName

// Paths 是本应用的完整目录布局。
type Paths struct {
	// UserDataDir 是用户数据根（如 %APPDATA%\Chiron）。
	UserDataDir string
	// LocalDir 是本地模式的专属子目录（如 <UserDataDir>\local）。
	LocalDir string
	// LogDir 是日志目录。
	LogDir string
	// StartupLog 是应用唯一可见的启动日志。
	// 打包后 stderr 不可见（-H windowsgui），排障全靠它。
	StartupLog string
	// RuntimeStateFile 记录运行态（pid / 端口），供外部工具与前端派生地址。
	RuntimeStateFile string
	// WorkspacesDir 是工作区根。
	WorkspacesDir string
	// UploadsDir 是用户上传落盘目录。
	UploadsDir string
	// CapabilitiesDir 是可选能力的安装根。
	CapabilitiesDir string
	// PGDir 是 PostgreSQL 数据目录。
	PGDir string
	// PGPasswordFile 存本地引擎的超级用户口令。
	PGPasswordFile string
	// CrashDir 存崩溃与退出报告。
	CrashDir string
}

// Default 以 userDataDir 为根推导出完整布局。
//
// 注意 PGDir / PGPasswordFile 的 `local/local` 嵌套是**既有事实**：
// LocalDir 已经是 <userData>\local，本地引擎的数据又放在它下面的 local 里。
// 这不是笔误，改动它会让老用户的数据目录失联。
func Default(userDataDir string) Paths {
	root := filepath.Clean(userDataDir)
	local := filepath.Join(root, "local")
	engineLocal := filepath.Join(local, "local")
	logDir := filepath.Join(root, "logs")
	return Paths{
		UserDataDir:      root,
		LocalDir:         local,
		LogDir:           logDir,
		StartupLog:       filepath.Join(logDir, "startup.log"),
		RuntimeStateFile: filepath.Join(local, "runtime-state.json"),
		WorkspacesDir:    filepath.Join(root, "workspaces"),
		UploadsDir:       filepath.Join(root, "uploads"),
		CapabilitiesDir:  filepath.Join(local, "capabilities"),
		PGDir:            filepath.Join(engineLocal, "pg"),
		PGPasswordFile:   filepath.Join(engineLocal, "pg-password"),
		CrashDir:         logDir,
	}
}

// Apply 应用配置文件里的覆盖项。
//
// 只支持能被"重置根"的字段：改根目录后派生字段会跟着重算，
// 避免只改了一半导致布局自相矛盾。
func (p *Paths) Apply(settings map[string]any) {
	if value, ok := stringValue(settings, "user_data_dir"); ok {
		*p = Default(value)
	}
	if value, ok := stringValue(settings, "log_dir"); ok {
		p.LogDir = value
		p.StartupLog = filepath.Join(value, "startup.log")
		p.CrashDir = value
	}
	if value, ok := stringValue(settings, "capabilities_dir"); ok {
		p.CapabilitiesDir = value
	}
	if value, ok := stringValue(settings, "workspaces_dir"); ok {
		p.WorkspacesDir = value
	}
	if value, ok := stringValue(settings, "uploads_dir"); ok {
		p.UploadsDir = value
	}
}

func stringValue(settings map[string]any, key string) (string, bool) {
	raw, ok := settings[key]
	if !ok {
		return "", false
	}
	text, ok := raw.(string)
	if !ok {
		return "", false
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	return text, true
}
