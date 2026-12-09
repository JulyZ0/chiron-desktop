package isolation

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestShadowCloneConstants(t *testing.T) {
	if ShadowTightFreeBytes != 8*1024*1024*1024 {
		t.Fatalf("阈值应是 8 GiB：%d", ShadowTightFreeBytes)
	}
	if ShadowStrategySerial != "serial-copy" {
		t.Fatalf("串行策略名不对：%q", ShadowStrategySerial)
	}
	if ShadowStrategyThreaded != "threaded-copy" {
		t.Fatalf("并行策略名不对：%q", ShadowStrategyThreaded)
	}
	if ShadowStrategyCheckout != "git-checkout" {
		t.Fatalf("checkout 策略名不对：%q", ShadowStrategyCheckout)
	}
	if ShadowCoWNone != "none" {
		t.Fatalf("CoW 占位不对：%q", ShadowCoWNone)
	}
	if ShadowAncestorProbeLimit != 64 {
		t.Fatalf("祖先上限不对：%d", ShadowAncestorProbeLimit)
	}
}

// ---------- 不变量 ----------

// **只有 serial 是可达策略**。
func TestShadowStrategiesReachability(t *testing.T) {
	if !IsReachableShadowStrategy(ShadowStrategySerial) {
		t.Fatal("serial 应可达")
	}
	// **这两个常量声明了但从未被返回**
	for _, unreachable := range []string{
		ShadowStrategyThreaded,
		ShadowStrategyCheckout,
		"",
		"mystery",
	} {
		if IsReachableShadowStrategy(unreachable) {
			t.Errorf("%q 不该可达", unreachable)
		}
	}
}

// **`ChooseShadowStrategy` 的两个分支返回同一个值**。
func TestChooseShadowStrategyDeadBranch(t *testing.T) {
	// 空间充足
	if got := ChooseShadowStrategy(ShadowVolumeInfo{FreeBytes: 100 * 1024 * 1024 * 1024}); got !=
		ShadowStrategySerial {
		t.Fatalf("应返回 serial：%q", got)
	}

	// 空间紧张
	if got := ChooseShadowStrategy(ShadowVolumeInfo{FreeBytes: 1024}); got !=
		ShadowStrategySerial {
		t.Fatalf("空间紧张也返回 serial：%q", got)
	}

	// 探测失败（free = 0）
	if got := ChooseShadowStrategy(ShadowVolumeInfo{FreeBytes: 0}); got !=
		ShadowStrategySerial {
		t.Fatalf("free=0 也返回 serial：%q", got)
	}

	// **任何输入都返回 serial**
	for _, free := range []int64{0, 1, ShadowTightFreeBytes - 1, ShadowTightFreeBytes,
		ShadowTightFreeBytes + 1, 1 << 40} {
		if got := ChooseShadowStrategy(ShadowVolumeInfo{FreeBytes: free}); got !=
			ShadowStrategySerial {
			t.Errorf("free=%d 时应返回 serial：%q", free, got)
		}
	}
}

// ---------- 存在祖先 ----------

// **六十四层上限 + 到根即停**。
//
// 路径用 `filepath.Join` 构造：`filepath.Dir` 在 Windows 上会把
// `\/a\/b` 转成 `\a`，硬编码 `/` 的测试数据会永远不匹配。
func TestShadowExistingAncestor(t *testing.T) {
	deep := filepath.Join("a", "b", "c")
	if got := ShadowExistingAncestor(deep, func(path string) bool {
		return path == deep
	}); got != deep {
		t.Fatalf("应是自己：%q", got)
	}

	// **向上找到 a**
	shallow := filepath.Join("a")
	deeper := filepath.Join("a", "b", "c", "d")
	got := ShadowExistingAncestor(deeper, func(path string) bool {
		return path == shallow
	})
	if got != shallow {
		t.Fatalf("应找到 a：%q", got)
	}

	// **一个都不存在 → 返回原路径**
	original := filepath.Join("x", "y", "z")
	if got := ShadowExistingAncestor(original, func(string) bool { return false }); got != original {
		t.Fatalf("应返回原路径：%q", got)
	}

	// nil 检查函数 → 返回原路径
	if got := ShadowExistingAncestor(original, nil); got != original {
		t.Fatalf("应是原路径：%q", got)
	}
}

// volumeNameOf 构造一个区分 root 与 source 的卷名探针。
//
// **必须区分两个路径**：都返回同一个值的话，跨卷用例
// 也会被判成同卷。第一版就是这么写错的。
func volumeNameOf(sameVolume bool) func(string) string {
	return func(path string) string {
		if sameVolume {
			return "vol-1"
		}
		if strings.Contains(path, "shadow") {
			return "vol-shadow"
		}
		return "vol-project"
	}
}

// ---------- 卷探测 ----------

// **CoW 要求「文件系统支持」与「同卷」同时成立**。
func TestProbeShadowVolumeCoW(t *testing.T) {
	cases := []struct {
		name       string
		fs         string
		sameVolume bool
		wantCoW    string
	}{
		{"refs 同卷", "refs", true, "block-clone"},
		{"refs 跨卷", "refs", false, ShadowCoWNone},
		{"btrfs 同卷", "btrfs", true, "reflink"},
		{"btrfs 跨卷", "btrfs", false, ShadowCoWNone},
		{"xfs 同卷", "xfs", true, "reflink"},
		{"apfs 同卷", "apfs", true, "clonefile"},
		{"apfs 跨卷", "apfs", false, ShadowCoWNone},
		{"ext4 同卷", "ext4", true, ShadowCoWNone},
		{"ntfs 同卷", "ntfs", true, ShadowCoWNone},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			options := ShadowProbeOptions{
				DiskUsage: func(string) (int64, int64, bool) {
					return 100 << 30, 200 << 30, true
				},
				VolumeName: volumeNameOf(testCase.sameVolume),
				FSName:     func(string) string { return testCase.fs },
				IsWindows:  false,
			}

			info := ProbeShadowVolume("/shadow", "/project", options)

			if info.CoW != testCase.wantCoW {
				t.Fatalf("CoW 应是 %q：%q", testCase.wantCoW, info.CoW)
			}
			// **两种路径命令的 `:` 都要留意**：这里角色是 flags 判定
		})
	}
}

// **卷名读不到 → 不算同卷**。
func TestProbeShadowVolumeEmptyVolumeName(t *testing.T) {
	options := ShadowProbeOptions{
		DiskUsage:  func(string) (int64, int64, bool) { return 100 << 30, 200 << 30, true },
		VolumeName: func(string) string { return "" }, // 读不到
		FSName:     func(string) string { return "refs" },
		IsWindows:  false,
	}

	info := ProbeShadowVolume("/shadow", "/project", options)

	if info.SameVolumeAsSource {
		t.Fatal("卷名读不到时不该判同卷")
	}
	// **因此也不能用 CoW**
	if info.CoW != ShadowCoWNone {
		t.Fatalf("不该用 CoW：%q", info.CoW)
	}
}

// **无 source 时同卷恒为真**。
func TestProbeShadowVolumeNoSource(t *testing.T) {
	options := ShadowProbeOptions{
		DiskUsage:  func(string) (int64, int64, bool) { return 100 << 30, 200 << 30, true },
		VolumeName: func(string) string { return "vol-1" },
		FSName:     func(string) string { return "refs" },
		IsWindows:  false,
	}

	info := ProbeShadowVolume("/shadow", "", options)

	if !info.SameVolumeAsSource {
		t.Fatal("无 source 时同卷应恒为真")
	}
	if info.CoW != "block-clone" {
		t.Fatalf("应可用 CoW：%q", info.CoW)
	}
}

// **磁盘用量失败时 free=0 且不报空间紧张**。
func TestProbeShadowVolumeDiskUsageFailure(t *testing.T) {
	options := ShadowProbeOptions{
		DiskUsage:  func(string) (int64, int64, bool) { return 0, 0, false },
		VolumeName: func(string) string { return "vol" },
		FSName:     func(string) string { return "ext4" },
		IsWindows:  false,
	}

	info := ProbeShadowVolume("/shadow", "/p", options)

	if info.FreeBytes != 0 {
		t.Fatalf("应是 0：%d", info.FreeBytes)
	}
	// **不该报空间紧张**
	for _, note := range info.Notes {
		if strings.Contains(note, "low free space") {
			t.Fatalf("探测失败不该报空间紧张：%v", info.Notes)
		}
	}
	// **但要有探测失败的 note**
	joined := strings.Join(info.Notes, "|")
	if !strings.Contains(joined, "disk usage unavailable") {
		t.Fatalf("应有失败说明：%v", info.Notes)
	}
	if info.TightFree() {
		t.Fatal("free=0 不该算紧张")
	}
}

// **空间紧张的 note 只在 0 < free < 8GiB 时出现**。
func TestProbeShadowVolumeTightFreeNote(t *testing.T) {
	makeOptions := func(freeBytes int64) ShadowProbeOptions {
		return ShadowProbeOptions{
			DiskUsage: func(string) (int64, int64, bool) {
				return freeBytes, 200 << 30, true
			},
			VolumeName: func(string) string { return "vol" },
			FSName:     func(string) string { return "ext4" },
		}
	}

	// **紧张**
	info := ProbeShadowVolume("/s", "/p", makeOptions(4<<30))
	joined := strings.Join(info.Notes, "|")
	if !strings.Contains(joined, "low free space") {
		t.Fatalf("应报空间紧张：%v", info.Notes)
	}
	// **note 里应含实测对比**
	if !strings.Contains(joined, "8.9s vs 3.4s") {
		t.Fatalf("应含实测数据：%v", info.Notes)
	}
	if !info.TightFree() {
		t.Fatal("应算紧张")
	}

	// **不紧张**
	info = ProbeShadowVolume("/s", "/p", makeOptions(100<<30))
	if strings.Contains(strings.Join(info.Notes, "|"), "low free space") {
		t.Fatalf("不该报紧张：%v", info.Notes)
	}
	if info.TightFree() {
		t.Fatal("不该算紧张")
	}

	// **恰好 8 GiB 不算紧张**
	info = ProbeShadowVolume("/s", "/p", makeOptions(ShadowTightFreeBytes))
	if info.TightFree() {
		t.Fatal("恰好 8 GiB 不该算紧张")
	}
}

// **跨卷时报「需要复制」**。
func TestProbeShadowVolumeCrossVolumeNote(t *testing.T) {
	options := ShadowProbeOptions{
		DiskUsage: func(string) (int64, int64, bool) { return 100 << 30, 200 << 30, true },
		VolumeName: func(path string) string {
			if path == "/shadow" {
				return "vol-a"
			}
			return "vol-b"
		},
		FSName: func(string) string { return "ext4" },
	}

	info := ProbeShadowVolume("/shadow", "/project", options)

	joined := strings.Join(info.Notes, "|")
	if !strings.Contains(joined, "different volume") {
		t.Fatalf("应报跨卷：%v", info.Notes)
	}
	if !strings.Contains(joined, "copy is required") {
		t.Fatalf("应说明需要复制：%v", info.Notes)
	}
}

// **Windows 上缺 ProjFS 要给出启用命令**。
func TestProbeShadowVolumeProjFSNotes(t *testing.T) {
	// Windows 缺 ProjFS
	options := ShadowProbeOptions{
		DiskUsage:  func(string) (int64, int64, bool) { return 100 << 30, 200 << 30, true },
		VolumeName: func(string) string { return "vol" },
		FSName:     func(string) string { return "ntfs" },
		IsWindows:  true,
		ProjFS:     func() bool { return false },
	}
	info := ProbeShadowVolume("/s", "/p", options)
	joined := strings.Join(info.Notes, "|")
	if !strings.Contains(joined, "Enable-WindowsOptionalFeature") {
		t.Fatalf("应给启用命令：%v", info.Notes)
	}
	if !strings.Contains(joined, "Client-ProjFS") {
		t.Fatalf("应含特性名：%v", info.Notes)
	}

	// Windows 有 ProjFS → 无该 note
	options.ProjFS = func() bool { return true }
	info = ProbeShadowVolume("/s", "/p", options)
	if strings.Contains(strings.Join(info.Notes, "|"), "ProjFS is not available") {
		t.Fatalf("不该报缺 ProjFS：%v", info.Notes)
	}
	if !info.ProjFS {
		t.Fatal("应标记有 ProjFS")
	}
}

// **非 Windows 且无 CoW 时说明原因**。
func TestProbeShadowVolumeNonWindowsNote(t *testing.T) {
	options := ShadowProbeOptions{
		DiskUsage:  func(string) (int64, int64, bool) { return 100 << 30, 200 << 30, true },
		VolumeName: func(string) string { return "vol" },
		FSName:     func(string) string { return "ext4" },
		IsWindows:  false,
	}

	info := ProbeShadowVolume("/s", "/p", options)
	joined := strings.Join(info.Notes, "|")

	if !strings.Contains(joined, "ProjFS is Windows-only") {
		t.Fatalf("应说明平台限制：%v", info.Notes)
	}
	// **应把实际文件系统与同卷状态写进说明**
	if !strings.Contains(joined, "fs=ext4") {
		t.Fatalf("应含实际 fs：%v", info.Notes)
	}
	if !strings.Contains(joined, "same_volume=true") {
		t.Fatalf("应含同卷状态：%v", info.Notes)
	}
}

// ---------- 磁盘用量映射 ----------

// **八个键，含派生字段**。
func TestShadowVolumeInfoAsDict(t *testing.T) {
	info := ShadowVolumeInfo{
		Root:               "/s",
		FS:                 "refs",
		FreeBytes:          4 << 30,
		TotalBytes:         100 << 30,
		SameVolumeAsSource: true,
		CoW:                "block-clone",
		ProjFS:             true,
		Notes:              []string{"a", "b"},
	}

	dict := info.AsDict()

	if len(dict) != 9 {
		t.Fatalf("应有 9 个键：%d", len(dict))
	}
	// **tight_free 是派生的**
	if dict["tight_free"] != true {
		t.Fatalf("应是紧张：%v", dict["tight_free"])
	}
	// **notes 是副本**
	notes, _ := dict["notes"].([]string)
	notes[0] = "mutated"
	if info.Notes[0] != "a" {
		t.Fatal("应是副本")
	}

	// **free 为 0 时 tight_free 是 false**
	zero := ShadowVolumeInfo{}.AsDict()
	if zero["tight_free"] != false {
		t.Fatal("free=0 不该算紧张")
	}
	// **恰好 8 GiB 时 false**
	exact := ShadowVolumeInfo{FreeBytes: ShadowTightFreeBytes}.AsDict()
	if exact["tight_free"] != false {
		t.Fatal("恰好不该算紧张")
	}
}

// ---------- ProjFS ----------

func TestShouldUseProjFS(t *testing.T) {
	// 非 Windows → false
	if ShouldUseProjFS(false, `C:\Windows`, func(string) bool { return true }) {
		t.Fatal("非 Windows 不该用")
	}

	// Windows + DLL 存在
	var probedPath string
	got := ShouldUseProjFS(true, `C:\Windows`, func(path string) bool {
		probedPath = path
		return true
	})
	if !got {
		t.Fatal("应可用")
	}
	// **探查的是 System32 下的 DLL**
	if !strings.HasSuffix(probedPath, ShadowProjFSDLL) {
		t.Fatalf("路径不对：%q", probedPath)
	}
	if !strings.Contains(probedPath, "System32") {
		t.Fatalf("应在 System32 下：%q", probedPath)
	}

	// Windows + DLL 不存在
	if ShouldUseProjFS(true, `C:\Windows`, func(string) bool { return false }) {
		t.Fatal("不该可用")
	}

	// **空 SystemRoot 用兜底**
	var fallbackPath string
	ShouldUseProjFS(true, "", func(path string) bool {
		fallbackPath = path
		return false
	})
	if !strings.Contains(fallbackPath, "Windows") {
		t.Fatalf("应兜底到 C:\\Windows：%q", fallbackPath)
	}

	// nil 检查函数
	if ShouldUseProjFS(true, `C:\Windows`, nil) {
		t.Fatal("nil 应返回 false")
	}
}

// ---------- 描述 ----------

func TestDescribeShadowVolume(t *testing.T) {
	info := ShadowVolumeInfo{
		FS:                 "refs",
		FreeBytes:          4 << 30,
		SameVolumeAsSource: true,
		CoW:                "block-clone",
		ProjFS:             true,
	}

	desc := DescribeShadowVolume(info)

	for _, expected := range []string{
		"fs=refs", "cow=block-clone", "free=4.0 GB",
		"same-volume", "projfs", "tight-free",
	} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}

	// **无标志时给占位**（free 与 fs 都不设）
	plain := DescribeShadowVolume(ShadowVolumeInfo{})
	if !strings.Contains(plain, "flags=-") {
		t.Fatalf("应给占位：%q", plain)
	}
	// **free 未知**
	if !strings.Contains(plain, "free=unknown") {
		t.Fatalf("应说未知：%q", plain)
	}
	// **fs 未知**
	if !strings.Contains(plain, "fs=unknown") {
		t.Fatalf("应说未知：%q", plain)
	}
	// **有 free 时显示具体值**
	withFree := DescribeShadowVolume(ShadowVolumeInfo{FreeBytes: 100 << 30})
	if !strings.Contains(withFree, "free=100.0 GB") {
		t.Fatalf("应显示具体值：%q", withFree)
	}
}

func TestDescribeShadowNotes(t *testing.T) {
	if got := DescribeShadowNotes(ShadowVolumeInfo{}); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	got := DescribeShadowNotes(ShadowVolumeInfo{Notes: []string{"第一", "第二"}})
	if !strings.Contains(got, "第一") || !strings.Contains(got, "\n") ||
		!strings.Contains(got, "第二") {
		t.Fatalf("应多行拼接：%q", got)
	}
}

// ---------- 端到端 ----------

// 完整探测：祖先查找 → 卷名 → CoW → notes。
func TestShadowCloneEndToEnd(t *testing.T) {
	// 影子根还不存在，但它的祖先存在
	existingBases := map[string]bool{"base": true, "sub": true}

	options := ShadowProbeOptions{
		// **按基名判断存在而不是全路径**：`filepath.Dir` 在 Windows 上
		// 会把 `/base` 变成 `\base`，硬编码 `/` 的键永远查不到。
		PathExists: func(path string) bool {
			return existingBases[filepath.Base(path)]
		},
		DiskUsage: func(string) (int64, int64, bool) {
			return 100 << 30, 500 << 30, true
		},
		// **按基名判断而不是全路径相等**：filepath.Dir 在
		// Windows 上会把 `/base` 变成 `\base`。
		VolumeName: func(path string) string {
			if filepath.Base(path) == "base" {
				return "vol-shadow"
			}
			return "vol-project"
		},
		FSName:    func(string) string { return "refs" },
		IsWindows: false,
	}

	info := ProbeShadowVolume("/base/shadow/new", "/project/sub", options)

	// 1. **根不为空**
	if info.Root == "" {
		t.Fatal("应记根路径")
	}
	// 2. **跨卷 → 无 CoW**
	if info.SameVolumeAsSource {
		t.Fatal("应判跨卷")
	}
	if info.CoW != ShadowCoWNone {
		t.Fatalf("跨卷不该有 CoW：%q", info.CoW)
	}
	// 3. **有跨卷 note**
	joined := strings.Join(info.Notes, "|")
	if !strings.Contains(joined, "different volume") {
		t.Fatalf("应报跨卷：%v", info.Notes)
	}
	// 4. **策略恒为 serial**
	if got := ChooseShadowStrategy(info); got != ShadowStrategySerial {
		t.Fatalf("应是 serial：%q", got)
	}
	// 5. **描述可读**
	desc := DescribeShadowVolume(info)
	if !strings.Contains(desc, "fs=refs") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 同卷 + refs 的完整链路。
func TestShadowCloneCoWEndToEnd(t *testing.T) {
	options := ShadowProbeOptions{
		PathExists: func(string) bool { return true },
		DiskUsage: func(string) (int64, int64, bool) {
			return 100 << 30, 500 << 30, true
		},
		VolumeName: func(string) string { return "vol-1" },
		FSName:     func(string) string { return "refs" },
		IsWindows:  false,
		ProjFS:     func() bool { return false },
	}

	info := ProbeShadowVolume("/base/shadow", "/project", options)

	// **同卷 + refs → block-clone**
	if !info.SameVolumeAsSource {
		t.Fatal("应判同卷")
	}
	if info.CoW != "block-clone" {
		t.Fatalf("应是 block-clone：%q", info.CoW)
	}
	// **非 Windows 且 cow 非 none → 不报「无零拷贝」的 note**
	for _, note := range info.Notes {
		if strings.Contains(note, "zero-copy is off") {
			t.Fatalf("有 CoW 时不该报零拷贝不可用：%v", info.Notes)
		}
	}
	// **磁盘充足 → 不报紧张**
	for _, note := range info.Notes {
		if strings.Contains(note, "low free space") {
			t.Fatalf("不该报紧张：%v", info.Notes)
		}
	}
}

// 探测的键路径拼接在各平台都正确。
func TestShadowProjFSDLLPath(t *testing.T) {
	var captured string
	ShouldUseProjFS(true, `C:\Windows`, func(path string) bool {
		captured = path
		return true
	})

	// **用 filepath.Join 而不是硬编码分隔符**
	want := filepath.Join(`C:\Windows`, "System32", ShadowProjFSDLL)
	if captured != want {
		t.Fatalf("路径不对：%q vs %q", captured, want)
	}
}
