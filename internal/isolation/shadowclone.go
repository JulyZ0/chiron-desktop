package isolation

import (
	"fmt"
	"path/filepath"
	"strings"
)

// 影子克隆的常量。对应 shadow/clone.py:10-14。
const (
	// ShadowTightFreeBytes 是「空间紧张」的判定阈值。
	//
	// **8 GiB**：低于这个值时创建会明显变慢（源实现的注释记录了
	// 实测：同一棵 88 MB 的树，满载卷上 8.9 秒 vs 3.4 秒）。
	ShadowTightFreeBytes = 8 * 1024 * 1024 * 1024
	// ShadowStrategySerial 是串行复制策略。
	ShadowStrategySerial = "serial-copy"
	// ShadowStrategyThreaded 是并行复制策略。
	//
	// **当前没有任何代码返回它**：`choose_strategy` 的两个分支
	// 都返回串行。这个常量与下一个都是为将来的策略选择预留的。
	ShadowStrategyThreaded = "threaded-copy"
	// ShadowStrategyCheckout 是 git checkout 策略。
	//
	// 同样未被返回。
	ShadowStrategyCheckout = "git-checkout"
	// ShadowCoWNone 表示没有写时复制支持。
	ShadowCoWNone = "none"
	// ShadowProjFSDLL 是 ProjFS 的动态库路径片段。
	ShadowProjFSDLL = "ProjectedFSLib.dll"
	// ShadowAncestorProbeLimit 是向上找存在祖先的层数上限。
	//
	// **64**：防止路径环导致死循环，同时远高于任何真实目录深度。
	ShadowAncestorProbeLimit = 64
)

// ShadowVolumeInfo 是一个卷的信息。
type ShadowVolumeInfo struct {
	Root               string
	FS                 string
	FreeBytes          int64
	TotalBytes         int64
	SameVolumeAsSource bool
	// CoW 是写时复制的类型：none / block-clone / reflink / clonefile。
	CoW    string
	ProjFS bool
	Notes  []string
}

// AsDict 把卷信息转成映射。
//
// 对应 `as_dict`。**八个键**，其中 `tight_free` 是派生字段：
// **`0 < free < 8GiB`** —— 0 表示探测失败，不算「紧张」。
func (v ShadowVolumeInfo) AsDict() map[string]any {
	notes := make([]string, len(v.Notes))
	copy(notes, v.Notes)
	return map[string]any{
		"root":                  v.Root,
		"fs":                    v.FS,
		"free_bytes":            v.FreeBytes,
		"total_bytes":           v.TotalBytes,
		"same_volume_as_source": v.SameVolumeAsSource,
		"cow":                   v.CoW,
		"projfs":                v.ProjFS,
		"tight_free":            v.FreeBytes > 0 && v.FreeBytes < ShadowTightFreeBytes,
		"notes":                 notes,
	}
}

// TightFree 判断空间是否紧张。
func (v ShadowVolumeInfo) TightFree() bool {
	return v.FreeBytes > 0 && v.FreeBytes < ShadowTightFreeBytes
}

// ---------- 探测注入 ----------

// ShadowDiskUsage 返回 (可用字节, 总字节, 是否有效)。
type ShadowDiskUsage func(path string) (int64, int64, bool)

// ShadowVolumeName 返回路径所在的卷名（空串表示读不到）。
type ShadowVolumeName func(path string) string

// ShadowFSName 返回路径所在的文件系统类型（小写）。
type ShadowFSName func(path string) string

// ShadowProjFSProbe 判断 ProjFS 是否可用。
type ShadowProjFSProbe func() bool

// ShadowProbeOptions 是卷探测的全部注入点。
type ShadowProbeOptions struct {
	DiskUsage  ShadowDiskUsage
	VolumeName ShadowVolumeName
	FSName     ShadowFSName
	ProjFS     ShadowProjFSProbe
	IsWindows  bool
	// PathExists 判断路径是否存在（用于向上找祖先）。
	PathExists func(path string) bool
}

// ---------- 存在祖先 ----------

// ShadowExistingAncestor 向上找到一个存在的祖先。
//
// 对应 `_existing_ancestor`。**六十四层上限 + 到根即停**：
// 影子根可能还不存在（首次创建），但它的某个祖先一定存在——
// 卷信息要从那个祖先上取。
//
// 一个都不存在时返回原路径，让调用方拿到一个明确失败的探测
// 而不是死循环。
func ShadowExistingAncestor(path string, pathExists func(string) bool) string {
	if pathExists == nil {
		return path
	}
	current := path
	for step := 0; step < ShadowAncestorProbeLimit; step++ {
		if pathExists(current) {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return path
}

// ---------- 卷探测 ----------

// ProbeShadowVolume 探测影子卷的信息。
//
// 对应 `_probe_cached`。**七步**：
//
//  1. 向上找存在的祖先（影子根可能还没建）
//  2. 没有 source 时用 root 自己当 source —— 那让同卷判定
//     退化成「自己和自己比」，结果恒为真
//  3. 磁盘用量（失败 → 0 + note）
//  4. 文件系统类型
//  5. **同卷判定：卷名非空且相等**
//  6. **CoW 判定要求「文件系统支持」与「同卷」同时成立**
//  7. 三条 notes：空间紧张 / 跨卷 / ProjFS 缺失
//
// `free_bytes and free_bytes < TIGHT` 那个 `and` 是有意的短路：
// 探测失败时 free 为 0，那表示「不知道」，不该报「空间不足」。
func ProbeShadowVolume(root, source string, options ShadowProbeOptions) ShadowVolumeInfo {
	exists := options.PathExists
	if exists == nil {
		exists = func(string) bool { return false }
	}

	probeRoot := ShadowExistingAncestor(root, exists)
	probeSource := probeRoot
	if source != "" {
		probeSource = ShadowExistingAncestor(source, exists)
	}

	notes := make([]string, 0, 4)

	freeBytes, totalBytes := int64(0), int64(0)
	if options.DiskUsage != nil {
		free, total, ok := options.DiskUsage(probeRoot)
		if ok {
			freeBytes, totalBytes = free, total
		} else {
			notes = append(notes, "disk usage unavailable")
		}
	} else {
		notes = append(notes, "disk usage unavailable")
	}

	fsName := "posix"
	if options.FSName != nil {
		if probed := options.FSName(probeRoot); probed != "" {
			fsName = probed
		}
	}

	rootVolume := ""
	if options.VolumeName != nil {
		rootVolume = options.VolumeName(probeRoot)
	}
	sourceVolume := ""
	if options.VolumeName != nil {
		sourceVolume = options.VolumeName(probeSource)
	}
	// **卷名读不到 → 不算同卷**
	sameVolume := rootVolume != "" && rootVolume == sourceVolume

	cow := ShadowCoWNone
	if sameVolume {
		switch fsName {
		case "refs":
			cow = "block-clone"
		case "btrfs", "xfs":
			cow = "reflink"
		case "apfs":
			cow = "clonefile"
		}
	}

	// **free 为 0 时不报空间紧张**（那是「不知道」）
	if freeBytes > 0 && freeBytes < ShadowTightFreeBytes {
		notes = append(notes, fmt.Sprintf(
			"low free space on shadow volume (%.1f GB): creation is slower on a "+
				"nearly-full volume (measured 8.9s vs 3.4s for the same 88 MB tree)",
			float64(freeBytes)/(1024*1024*1024)))
	}
	if !sameVolume {
		notes = append(notes, "shadow root is on a different volume than the project; "+
			"copy is required")
	}

	projfs := false
	if options.ProjFS != nil {
		projfs = options.ProjFS()
	}
	if options.IsWindows {
		if !projfs {
			notes = append(notes,
				"ProjFS is not available on this machine; the zero-copy strategy needs "+
					"`Enable-WindowsOptionalFeature -Online -FeatureName Client-ProjFS`")
		}
	} else if cow == ShadowCoWNone {
		notes = append(notes, fmt.Sprintf(
			"ProjFS is Windows-only and unavailable on this platform; zero-copy is off "+
				"because fs=%s with same_volume=%v offers no reflink/clonefile support",
			orUnknownFS(fsName), sameVolume))
	}

	return ShadowVolumeInfo{
		Root:               root,
		FS:                 fsName,
		FreeBytes:          freeBytes,
		TotalBytes:         totalBytes,
		SameVolumeAsSource: sameVolume,
		CoW:                cow,
		ProjFS:             projfs,
		Notes:              notes,
	}
}

// orUnknownFS 空值给占位。
func orUnknownFS(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}

// ShouldUseProjFS 判断是否用 Windows ProjFS 的零拷贝路径。
//
// `projfs_available()` 的实现是「非 Windows → false；
// 否则看 `SystemRoot/System32/ProjectedFSLib.dll` 是否存在」。
func ShouldUseProjFS(isWindows bool, systemRoot string, pathExists func(string) bool) bool {
	if !isWindows {
		return false
	}
	if strings.TrimSpace(systemRoot) == "" {
		systemRoot = `C:\Windows`
	}
	dllPath := filepath.Join(systemRoot, "System32", ShadowProjFSDLL)
	if pathExists == nil {
		return false
	}
	return pathExists(dllPath)
}

// ---------- 策略选择 ----------

// ChooseShadowStrategy 选择物化策略。
//
// 对应 `choose_strategy`。**这是一处源实现的死分支**：
//
//	if info.free_bytes and info.free_bytes < TIGHT_FREE_BYTES:
//	    return STRATEGY_SERIAL
//	return STRATEGY_SERIAL          # ← 与上面同一个值
//
// `STRATEGY_THREADED` 与 `STRATEGY_CHECKOUT` 声明了但**从未被
// 返回**。迁移保留这个行为——它是可观测语义（调用方只会拿到
// serial），但注释与常量说明要标明「这两个值当前不可达」。
func ChooseShadowStrategy(info ShadowVolumeInfo) string {
	return ShadowStrategySerial
}

// IsReachableShadowStrategy 判断一个策略值是否可能被返回。
//
// 用来在测试里锁住「只有 serial 可达」这个事实。
func IsReachableShadowStrategy(strategy string) bool {
	return strategy == ShadowStrategySerial
}

// DescribeShadowVolume 返回卷信息的一行描述。
func DescribeShadowVolume(info ShadowVolumeInfo) string {
	free := "unknown"
	if info.FreeBytes > 0 {
		free = fmt.Sprintf("%.1f GB", float64(info.FreeBytes)/(1024*1024*1024))
	}
	flags := make([]string, 0, 3)
	if info.SameVolumeAsSource {
		flags = append(flags, "same-volume")
	}
	if info.ProjFS {
		flags = append(flags, "projfs")
	}
	if info.TightFree() {
		flags = append(flags, "tight-free")
	}
	flagText := "-"
	if len(flags) > 0 {
		flagText = strings.Join(flags, ",")
	}
	return fmt.Sprintf("shadow volume: fs=%s cow=%s free=%s flags=%s notes=%d",
		orUnknownFS(info.FS), info.CoW, free, flagText, len(info.Notes))
}

// DescribeShadowNotes 把 notes 拼成多行文本。
func DescribeShadowNotes(info ShadowVolumeInfo) string {
	if len(info.Notes) == 0 {
		return ""
	}
	return strings.Join(info.Notes, "\n")
}
