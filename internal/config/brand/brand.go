// Package brand 集中定义产品标识与仓库身份。
//
// 为什么集中：`gh_JulyZ0_chiron` 这个平台数据目录名在 4 个包里各写了一遍
// （device / ops / secure / window），`Chiron` 另有若干处，
// repo slug 也在更新器与能力下载两处各写一遍。改一个忘一个就会让
// "同一份数据被当成两个目录"，或更新器去查一个不存在的仓库。
//
// 约定：本包只依赖标准库，且**不含可变全局**。需要按环境覆盖的项（如 GitHub API 基址）
// 放在 endpoints 包，用函数读取。
package brand

const (
	// AppName 是面向用户的产品名（窗口标题、日志前缀）。
	AppName = "Chiron"
	// AppID 是系统级标识（通知、单实例、注册表项的前缀）。
	AppID = "com.chiron.desktop"
	// RepoSlug 是本仓库的 owner/name，更新器与能力下载都指向它。
	RepoSlug = "JulyZ0/chiron-desktop"
	// UserDataDirName 是本应用的用户数据目录名（位于 %APPDATA% 下）。
	UserDataDirName = "Chiron"
	// PlatformUserDataDirName 是早期平台式数据目录名。
	//
	// 这是**历史事实**：旧版本按 Electron 的 appId 规则生成目录，
	// 现有用户的数据还在那里。保留它用于迁移与识别旧数据，
	// 改名会让老用户的数据失联。
	PlatformUserDataDirName = "gh_JulyZ0_chiron"
	// LegacyUserDataDirName 是更早一版的目录名（wipe 流程要识别它）。
	LegacyUserDataDirName = "gh_Athenavi_chiron"
)

// LegacyUserDataDirNames 是需要被识别/清理的更早目录名。
//
// wipe 流程要靠它找到旧数据；新增只追加，不删除已有项。
var LegacyUserDataDirNames = []string{
	LegacyUserDataDirName,
}
