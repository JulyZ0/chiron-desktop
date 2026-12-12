package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckpointGcConstants(t *testing.T) {
	if CheckpointDefaultRetentionDays != 90 {
		t.Fatalf("默认保留期不对：%d", CheckpointDefaultRetentionDays)
	}
	if CheckpointMaxRetentionDays != 3650 {
		t.Fatalf("上限不对：%d", CheckpointMaxRetentionDays)
	}
	if CheckpointMinUnreferencedAgeSeconds != 3600.0 {
		t.Fatalf("硬下限不对：%v", CheckpointMinUnreferencedAgeSeconds)
	}
	if CheckpointRefPrefix != "refs/chiron/checkpoints/" {
		t.Fatalf("前缀不对：%q", CheckpointRefPrefix)
	}
	if CheckpointGcPlannedMax != 200 {
		t.Fatalf("计划上限不对：%d", CheckpointGcPlannedMax)
	}
	if CheckpointPatchIdMaxChars != 64 {
		t.Fatalf("id 上限不对：%d", CheckpointPatchIdMaxChars)
	}
}

// ---------- 保留期钳制 ----------

// **负数 → 默认值，不是 0**。
func TestClampRetentionDays(t *testing.T) {
	// 正常
	if got := ClampRetentionDays(30); got != 30 {
		t.Fatalf("应保留：%d", got)
	}

	// **负数退回默认**（不是「立即过期」）
	if got := ClampRetentionDays(-1); got != CheckpointDefaultRetentionDays {
		t.Fatalf("负数应退回默认：%d", got)
	}
	if got := ClampRetentionDays(-9999); got != CheckpointDefaultRetentionDays {
		t.Fatalf("负数应退回默认：%d", got)
	}

	// 超过上限
	if got := ClampRetentionDays(99999); got != CheckpointMaxRetentionDays {
		t.Fatalf("应夹到上限：%d", got)
	}

	// 零保留
	if got := ClampRetentionDays(0); got != 0 {
		t.Fatalf("0 应保留：%d", got)
	}

	// 字符串
	if got := ClampRetentionDays("45"); got != 45 {
		t.Fatalf("应解析字符串：%d", got)
	}

	// **非数字 → 默认**
	for _, invalid := range []any{"abc", "", nil, true, map[string]any{}} {
		if got := ClampRetentionDays(invalid); got != CheckpointDefaultRetentionDays {
			t.Errorf("%v 应退回默认：%d", invalid, got)
		}
	}

	// 浮点整数可用
	if got := ClampRetentionDays(float64(7)); got != 7 {
		t.Fatalf("浮点整数应可用：%d", got)
	}
	// **非整数浮点不可用**
	if got := ClampRetentionDays(7.5); got != CheckpointDefaultRetentionDays {
		t.Fatalf("非整数应退回默认：%d", got)
	}
}

// ---------- 哈希校验 ----------

func TestValidCheckpointSha(t *testing.T) {
	// 合法：7 到 64 位
	for _, valid := range []string{
		"abc1234",
		strings.Repeat("a", 40),
		strings.Repeat("f", 64),
		"ABC1234", // 大写也接受（内部转小写）
	} {
		if !ValidCheckpointSha(valid) {
			t.Errorf("%q 应合法", valid)
		}
	}

	// 非法
	//
	// 注意 `"abc1234\n"` 不在这个列表里：源实现先
	// `(commit_sha or "").strip().lower()` 再匹配，所以带换行的
	// 输入被视为合法。这一点是测试纠正的。
	for _, invalid := range []string{
		"", "abc123", strings.Repeat("a", 65), "xyz9999", "abc 1234",
	} {
		if ValidCheckpointSha(invalid) {
			t.Errorf("%q 应非法", invalid)
		}
	}

	// **带换行的输入被 trim 后合法**
	if !ValidCheckpointSha("abc1234\n") {
		t.Fatal("应先 trim 再匹配")
	}
}

func TestValidCheckpointPatchSha(t *testing.T) {
	if !ValidCheckpointPatchSha(strings.Repeat("a", 64)) {
		t.Fatal("64 位应合法")
	}
	for _, invalid := range []string{"", strings.Repeat("a", 63), strings.Repeat("a", 65), "xyz"} {
		if ValidCheckpointPatchSha(invalid) {
			t.Errorf("%q 应非法", invalid)
		}
	}
}

// ---------- 存储文件遍历 ----------

// makeStoreFile 在内容寻址存储里放一个文件。
func makeStoreFile(t *testing.T, storeRoot, digest string, size int) string {
	t.Helper()
	shard := filepath.Join(storeRoot, digest[:2])
	if err := os.MkdirAll(shard, 0o755); err != nil {
		t.Fatalf("建分片失败：%v", err)
	}
	path := filepath.Join(shard, digest[2:])
	payload := make([]byte, size)
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	return path
}

// **只接受合法摘要形态的文件**。
func TestIterCheckpointStoreFiles(t *testing.T) {
	storeRoot := t.TempDir()
	valid := strings.Repeat("a", 64)
	makeStoreFile(t, storeRoot, valid, 100)

	// **各种垃圾项**
	shard := filepath.Join(storeRoot, "bb")
	_ = os.MkdirAll(shard, 0o755)
	_ = os.WriteFile(filepath.Join(shard, "not-hex-at-all"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(shard, strings.Repeat("c", 63)), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(shard, strings.Repeat("d", 62)+".tmp"), []byte("x"), 0o644)
	// 三字符分片名
	_ = os.MkdirAll(filepath.Join(storeRoot, "ccc"), 0o755)

	files := IterCheckpointStoreFiles(storeRoot)

	if len(files) != 1 {
		t.Fatalf("应只 1 个：%d（%v）", len(files), files)
	}
	if files[0].Digest != valid {
		t.Fatalf("摘要不对：%q", files[0].Digest)
	}
	if files[0].Size != 100 {
		t.Fatalf("大小不对：%d", files[0].Size)
	}
}

// 非目录返回空。
func TestIterCheckpointStoreFilesNotDir(t *testing.T) {
	if got := IterCheckpointStoreFiles(filepath.Join(t.TempDir(), "missing")); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **按摘要排序**。
func TestIterCheckpointStoreFilesSorted(t *testing.T) {
	storeRoot := t.TempDir()
	// 故意乱序写入
	digests := []string{
		strings.Repeat("c", 64),
		strings.Repeat("a", 64),
		strings.Repeat("b", 64),
	}
	for _, digest := range digests {
		makeStoreFile(t, storeRoot, digest, 10)
	}

	files := IterCheckpointStoreFiles(storeRoot)

	if len(files) != 3 {
		t.Fatalf("应有 3 个：%d", len(files))
	}
	for index := 1; index < len(files); index++ {
		if files[index-1].Digest > files[index].Digest {
			t.Fatalf("应排序：%v", files)
		}
	}
}

// ---------- GC 计划 ----------

// **两级截止：保留期 + 一小时硬下限**。
func TestPlanCheckpointGc(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0

	// 一个被引用
	live := strings.Repeat("1", 64)
	makeStoreFile(t, storeRoot, live, 10)
	// 一个很旧且未引用
	old := strings.Repeat("2", 64)
	oldPath := makeStoreFile(t, storeRoot, old, 20)
	// 一个很新且未引用
	fresh := strings.Repeat("3", 64)
	makeStoreFile(t, storeRoot, fresh, 30)

	// 把 old 的 mtime 设成 100 天前
	oldTime := int64(now-100*CheckpointSecondsPerDay) * 1_000_000_000
	_ = os.Chtimes(oldPath, timeAt(oldTime), timeAt(oldTime))

	plan := PlanCheckpointGc(storeRoot, GcPlanInput{
		Referenced:    []string{live},
		RetentionDays: 90,
		Now:           now,
	})

	// **只有 old 过期**
	if len(plan.Expired) != 1 {
		t.Fatalf("应只 1 个过期：%v", plan.Expired)
	}
	if plan.Expired[0].Digest != old {
		t.Fatalf("过期的应是 old：%q", plan.Expired[0].Digest)
	}
	// **fresh 被一小时下限保住**
	if plan.KeptYoung != 1 {
		t.Fatalf("应有 1 个被保：%d", plan.KeptYoung)
	}
}

// **保留期设成 0 时一小时下限仍生效**。
func TestPlanCheckpointGcFloorWins(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0

	// 30 分钟前（低于一小时）
	recent := strings.Repeat("4", 64)
	recentPath := makeStoreFile(t, storeRoot, recent, 10)
	recentTime := int64(now-1800) * 1_000_000_000
	_ = os.Chtimes(recentPath, timeAt(recentTime), timeAt(recentTime))

	// 保留期 0 天 → cutoff = now
	plan := PlanCheckpointGc(storeRoot, GcPlanInput{
		RetentionDays: 0,
		Now:           now,
	})

	// **仍被硬下限保住**
	if len(plan.Expired) != 0 {
		t.Fatalf("不该过期：%v", plan.Expired)
	}
	if plan.KeptYoung != 1 {
		t.Fatalf("应被保：%d", plan.KeptYoung)
	}

	// 两小时前 → 过期
	older := strings.Repeat("5", 64)
	olderPath := makeStoreFile(t, storeRoot, older, 10)
	olderTime := int64(now-7200) * 1_000_000_000
	_ = os.Chtimes(olderPath, timeAt(olderTime), timeAt(olderTime))

	plan = PlanCheckpointGc(storeRoot, GcPlanInput{RetentionDays: 0, Now: now})
	if len(plan.Expired) != 1 {
		t.Fatalf("两小时前应过期：%v", plan.Expired)
	}
}

// **空摘要不进活集合**。
func TestPlanCheckpointGcIgnoresEmptyReference(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0

	digest := strings.Repeat("6", 64)
	path := makeStoreFile(t, storeRoot, digest, 10)
	oldTime := int64(now-100*CheckpointSecondsPerDay) * 1_000_000_000
	_ = os.Chtimes(path, timeAt(oldTime), timeAt(oldTime))

	plan := PlanCheckpointGc(storeRoot, GcPlanInput{
		Referenced:    []string{"", "", digest},
		RetentionDays: 90,
		Now:           now,
	})

	// digest 被引用 → 不过期
	if len(plan.Expired) != 0 {
		t.Fatalf("被引用不该过期：%v", plan.Expired)
	}
}

// timeAt 把纳秒时间戳转成 time.Time。
func timeAt(unixNano int64) time.Time {
	return time.Unix(0, unixNano)
}

// ---------- 补丁存储 ----------

// **白名单归一 + 截断**。
func TestCheckpointPatchDir(t *testing.T) {
	root := t.TempDir()

	// 正常
	dir, err := CheckpointPatchDir(root, "session-1_abc")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasSuffix(dir, "session-1_abc") {
		t.Fatalf("路径不对：%q", dir)
	}

	// **去掉非法字符**
	dir, err = CheckpointPatchDir(root, "a/b/../c d")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	base := filepath.Base(dir)
	if strings.Contains(base, "/") || strings.Contains(base, " ") || strings.Contains(base, ".") {
		t.Fatalf("应去掉非法字符：%q", base)
	}

	// **全是非法字符 → 报错**
	if _, err := CheckpointPatchDir(root, "///..."); err == nil {
		t.Fatal("应报错")
	}
	if _, err := CheckpointPatchDir(root, ""); err == nil {
		t.Fatal("空 id 应报错")
	}

	// 截断到 64
	longID := strings.Repeat("a", 100)
	dir, err = CheckpointPatchDir(root, longID)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(filepath.Base(dir)) != CheckpointPatchIdMaxChars {
		t.Fatalf("应截到 64：%d", len(filepath.Base(dir)))
	}
}

// **内容寻址 + 幂等**。
func TestPutCheckpointPatch(t *testing.T) {
	root := t.TempDir()
	data := []byte("patch content")

	digest, err := PutCheckpointPatch(root, "cp-1", data)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(digest) != 64 {
		t.Fatalf("摘要应是 64 位：%d", len(digest))
	}

	// **重复写同内容 → 同摘要**
	second, err := PutCheckpointPatch(root, "cp-1", data)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if second != digest {
		t.Fatalf("应幂等：%q vs %q", digest, second)
	}

	// **没有临时文件残留**
	entries, _ := os.ReadDir(filepath.Join(root, "cp-1"))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("不该残留临时文件：%q", entry.Name())
		}
	}

	// **空数据返回空串**
	empty, err := PutCheckpointPatch(root, "cp-1", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if empty != "" {
		t.Fatalf("空数据应返回空串：%q", empty)
	}
}

// 往返。
func TestCheckpointPatchRoundTrip(t *testing.T) {
	root := t.TempDir()
	data := []byte("往返内容")

	digest, _ := PutCheckpointPatch(root, "cp-1", data)

	read := GetCheckpointPatch(root, "cp-1", digest)
	if string(read) != string(data) {
		t.Fatalf("往返不对：%q", read)
	}

	// **非法摘要 → nil**
	if got := GetCheckpointPatch(root, "cp-1", "not-a-sha"); got != nil {
		t.Fatalf("非法摘要应 nil：%q", got)
	}
	if got := GetCheckpointPatch(root, "cp-1", strings.Repeat("a", 63)); got != nil {
		t.Fatalf("长度不对应 nil：%q", got)
	}
	// 不存在
	if got := GetCheckpointPatch(root, "cp-1", strings.Repeat("f", 64)); got != nil {
		t.Fatalf("不存在应 nil：%q", got)
	}
	// 非法 id
	if got := GetCheckpointPatch(root, "///", digest); got != nil {
		t.Fatalf("非法 id 应 nil：%q", got)
	}
}

// ---------- 补丁 GC ----------

// **scanned 统计所有文件**。
func TestGcCheckpointPatches(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "cp-1")
	_ = os.MkdirAll(folder, 0o755)

	now := 1_000_000.0
	// 一个旧文件
	old := filepath.Join(folder, "old")
	_ = os.WriteFile(old, make([]byte, 50), 0o644)
	oldTime := int64(now-60*CheckpointSecondsPerDay) * 1_000_000_000
	_ = os.Chtimes(old, timeAt(oldTime), timeAt(oldTime))
	// 一个新文件
	fresh := filepath.Join(folder, "fresh")
	_ = os.WriteFile(fresh, make([]byte, 30), 0o644)

	result := GcCheckpointPatches(root, 30, true, now)

	// **scanned 含未过期的**
	if result.Scanned != 2 {
		t.Fatalf("应统计 2 个：%d", result.Scanned)
	}
	// dry run 不删
	if result.Deleted != 0 {
		t.Fatalf("dry run 不该删：%d", result.Deleted)
	}
	// **但累计 freed**
	if result.FreedBytes != 50 {
		t.Fatalf("应累计 50 字节：%d", result.FreedBytes)
	}
	// 文件还在
	if _, err := os.Stat(old); err != nil {
		t.Fatal("dry run 不该删文件")
	}

	// 实际执行
	result = GcCheckpointPatches(root, 30, false, now)
	if result.Deleted != 1 {
		t.Fatalf("应删 1 个：%d", result.Deleted)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("应已删除")
	}
	// 新文件还在
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("不该删新文件")
	}
}

// **负保留期按 0 处理**。
func TestGcCheckpointPatchesNegativeRetention(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "cp")
	_ = os.MkdirAll(folder, 0o755)
	path := filepath.Join(folder, "f")
	_ = os.WriteFile(path, []byte("x"), 0o644)

	now := 1_000_000.0
	// 两小时前
	mtime := int64(now-7200) * 1_000_000_000
	_ = os.Chtimes(path, timeAt(mtime), timeAt(mtime))

	// **负保留期不报错，按 0 处理 → 两小时前的会过期**
	result := GcCheckpointPatches(root, -5, false, now)

	if result.Deleted != 1 {
		t.Fatalf("负保留期应按 0 处理：%d", result.Deleted)
	}
}

// 非目录返回零值。
func TestGcCheckpointPatchesNotDir(t *testing.T) {
	result := GcCheckpointPatches(filepath.Join(t.TempDir(), "missing"), 30, false, 1000)

	if result.Scanned != 0 || result.Deleted != 0 || result.FreedBytes != 0 {
		t.Fatalf("应是零值：%+v", result)
	}
}

// ---------- GC 执行 ----------

// **dry run 的 deleted 是「将会删除」**。
func TestExecuteCheckpointGcDryRun(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0

	digest := strings.Repeat("7", 64)
	path := makeStoreFile(t, storeRoot, digest, 42)
	oldTime := int64(now-100*CheckpointSecondsPerDay) * 1_000_000_000
	_ = os.Chtimes(path, timeAt(oldTime), timeAt(oldTime))

	report := ExecuteCheckpointGc(CheckpointGcExecuteInput{
		StoreRoot:     storeRoot,
		RetentionDays: 90,
		DryRun:        true,
		Now:           now,
	})

	if report.Expired != 1 {
		t.Fatalf("应 1 个过期：%d", report.Expired)
	}
	// **deleted 报的是计划数**
	if report.Deleted != 1 {
		t.Fatalf("dry run 应报计划数：%d", report.Deleted)
	}
	if report.FreedBytes != 42 {
		t.Fatalf("应报将释放的字节：%d", report.FreedBytes)
	}
	if !report.DryRun {
		t.Fatal("应标 dry run")
	}
	// 文件还在
	if _, err := os.Stat(path); err != nil {
		t.Fatal("dry run 不该删文件")
	}
}

// 实际执行。
func TestExecuteCheckpointGcExecute(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0

	digest := strings.Repeat("8", 64)
	path := makeStoreFile(t, storeRoot, digest, 42)
	oldTime := int64(now-100*CheckpointSecondsPerDay) * 1_000_000_000
	_ = os.Chtimes(path, timeAt(oldTime), timeAt(oldTime))

	report := ExecuteCheckpointGc(CheckpointGcExecuteInput{
		StoreRoot:     storeRoot,
		RetentionDays: 90,
		DryRun:        false,
		Now:           now,
	})

	if report.Deleted != 1 {
		t.Fatalf("应删 1 个：%d", report.Deleted)
	}
	if report.FreedBytes != 42 {
		t.Fatalf("应释放 42 字节：%d", report.FreedBytes)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("应已删除")
	}
	// **空分片目录被清掉**
	if _, err := os.Stat(filepath.Join(storeRoot, digest[:2])); err == nil {
		t.Fatal("空分片应被清掉")
	}
}

// **orphan 只统计过期且不在清单里的**。
func TestExecuteCheckpointGcOrphan(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0

	// 两个都过期：一个在清单里，一个不在
	inManifest := strings.Repeat("9", 64)
	notInManifest := strings.Repeat("a", 64)
	oldTime := int64(now-100*CheckpointSecondsPerDay) * 1_000_000_000
	for _, digest := range []string{inManifest, notInManifest} {
		path := makeStoreFile(t, storeRoot, digest, 10)
		_ = os.Chtimes(path, timeAt(oldTime), timeAt(oldTime))
	}

	report := ExecuteCheckpointGc(CheckpointGcExecuteInput{
		StoreRoot:       storeRoot,
		ManifestDigests: []string{inManifest},
		RetentionDays:   90,
		DryRun:          true,
		Now:             now,
	})

	if report.Expired != 2 {
		t.Fatalf("应 2 个过期：%d", report.Expired)
	}
	// **orphan 只有 1 个**
	if report.Orphan != 1 {
		t.Fatalf("orphan 应是 1：%d", report.Orphan)
	}
}

// **planned 截到 200**。
func TestExecuteCheckpointGcPlannedLimit(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0
	oldTime := int64(now-100*CheckpointSecondsPerDay) * 1_000_000_000

	// 造 5 个过期文件（用不同的分片避免同目录）
	for index := 0; index < 5; index++ {
		prefix := fmt.Sprintf("%02x", index)
		digest := prefix + strings.Repeat("a", 62)
		path := makeStoreFile(t, storeRoot, digest, 1)
		_ = os.Chtimes(path, timeAt(oldTime), timeAt(oldTime))
	}

	report := ExecuteCheckpointGc(CheckpointGcExecuteInput{
		StoreRoot:     storeRoot,
		RetentionDays: 90,
		DryRun:        true,
		Now:           now,
	})

	if len(report.Planned) != 5 {
		t.Fatalf("应有 5 项：%v", report.Planned)
	}
	// 上限 200 时只有 5 个，不截断
	if len(report.Planned) > CheckpointGcPlannedMax {
		t.Fatalf("不该超上限：%d", len(report.Planned))
	}
}

// 报告转字典。
func TestCheckpointGcReportAsDict(t *testing.T) {
	report := CheckpointGcReport{
		Scanned:      5,
		Referenced:   3,
		Deleted:      2,
		FreedBytes:   1024,
		DryRun:       true,
		Expired:      2,
		Orphan:       1,
		KeptYoung:    1,
		StoreFiles:   6,
		StoreBytes:   4096,
		Refs:         5,
		Commits:      4,
		TreePaths:    100,
		DanglingRefs: []string{"refs/x"},
		Failed:       []CheckpointGcFailure{{Path: "abc", Error: "boom"}},
		Planned:      []string{"abc"},
	}

	dict := report.AsDict()

	// **16 个键**
	if len(dict) != 16 {
		t.Fatalf("应有 16 个键：%d", len(dict))
	}
	if dict["scanned"] != 5 {
		t.Fatalf("scanned 不对：%v", dict["scanned"])
	}
	// **failed 是对象数组**
	failed, isSlice := dict["failed"].([]map[string]any)
	if !isSlice || len(failed) != 1 {
		t.Fatalf("failed 不对：%v", dict["failed"])
	}
	if failed[0]["error"] != "boom" {
		t.Fatalf("错误不对：%v", failed[0])
	}
}

// ---------- 引用名解析 ----------

func TestParseCheckpointRefName(t *testing.T) {
	// 正常
	ref, ok := ParseCheckpointRefName("refs/chiron/checkpoints/sess-1/3-auto")
	if !ok {
		t.Fatal("应解析成功")
	}
	if ref.Session != "sess-1" {
		t.Fatalf("会话不对：%q", ref.Session)
	}
	if ref.Seq != 3 {
		t.Fatalf("序号不对：%d", ref.Seq)
	}
	if ref.Kind != "auto" {
		t.Fatalf("种类不对：%q", ref.Kind)
	}

	// **会话 id 可以含斜杠**
	ref, ok = ParseCheckpointRefName("refs/chiron/checkpoints/a/b/7-manual")
	if !ok {
		t.Fatal("应解析成功")
	}
	if ref.Session != "a/b" {
		t.Fatalf("会话应含斜杠：%q", ref.Session)
	}

	// **各种非法**
	for _, invalid := range []string{
		"refs/other/sess/1-auto",           // 前缀不对
		"refs/chiron/checkpoints/",         // 空 tail
		"refs/chiron/checkpoints/x",        // 没有斜杠
		"refs/chiron/checkpoints/x/1",      // 没有连字符
		"refs/chiron/checkpoints/x/1-",     // 空 kind
		"refs/chiron/checkpoints/x/a-auto", // 序号不是数字
		"refs/chiron/checkpoints//1-auto",  // 空会话
	} {
		if _, ok := ParseCheckpointRefName(invalid); ok {
			t.Errorf("%q 应拒绝", invalid)
		}
	}
}

// **ts 为 0 时不保护**（危险的宽容，保留源行为）。
func TestShouldPruneCheckpointRef(t *testing.T) {
	ref := CheckpointRefName{Session: "s", Seq: 1, Kind: "auto"}
	live := map[CheckpointRefKey]struct{}{}

	// 可删（旧时间）
	if !ShouldPruneCheckpointRef(ref, 100, live, 1000) {
		t.Fatal("旧引用应可删")
	}

	// **活引用不删**
	live[CheckpointRefKey{Session: "s", Seq: 1, Kind: "auto"}] = struct{}{}
	if ShouldPruneCheckpointRef(ref, 100, live, 1000) {
		t.Fatal("活引用不该删")
	}
	delete(live, CheckpointRefKey{Session: "s", Seq: 1, Kind: "auto"})

	// **新引用不删**
	if ShouldPruneCheckpointRef(ref, 2000, live, 1000) {
		t.Fatal("新引用不该删")
	}

	// **ts == 0 → 可删**（未知时间不保护）
	if !ShouldPruneCheckpointRef(ref, 0, live, 1000) {
		t.Fatal("ts 为 0 应可删")
	}
}

// ---------- 预览结果 ----------

func TestCheckpointPreviewResultAsDict(t *testing.T) {
	result := CheckpointPreviewResult{
		Restored:         []string{"a"},
		Added:            []string{"b"},
		Removed:          []string{"c"},
		ProtectedRemoved: []string{"d"},
		Unsupported:      []string{"e"},
		SparseSkipped:    []string{"f"},
		UntrackedOmitted: true,
		CurrentFiles:     10,
		CurrentBytes:     1000,
		TargetFiles:      20,
		TargetBytes:      2000,
	}

	dict := result.AsDict()

	// **11 个键**
	if len(dict) != 11 {
		t.Fatalf("应有 11 个键：%d", len(dict))
	}
	if dict["untracked_omitted"] != true {
		t.Fatalf("标志不对：%v", dict["untracked_omitted"])
	}
	if dict["current_bytes"] != int64(1000) {
		t.Fatalf("字节不对：%v", dict["current_bytes"])
	}
}

// ---------- 描述 ----------

func TestDescribeCheckpointGc(t *testing.T) {
	report := CheckpointGcReport{
		DryRun:     true,
		Expired:    3,
		StoreFiles: 10,
		Deleted:    3,
		Orphan:     1,
		KeptYoung:  2,
		FreedBytes: 4096,
	}

	desc := DescribeCheckpointGc(report)

	if !strings.Contains(desc, "dry-run") {
		t.Fatalf("应标 dry-run：%q", desc)
	}
	if !strings.Contains(desc, "3/10 expired") {
		t.Fatalf("应含过期比：%q", desc)
	}
	if !strings.Contains(desc, "1 orphan") {
		t.Fatalf("应含 orphan：%q", desc)
	}
	if !strings.Contains(desc, "4096 freed") {
		t.Fatalf("应含释放量：%q", desc)
	}

	// 执行模式
	report.DryRun = false
	if got := DescribeCheckpointGc(report); !strings.Contains(got, "execute") {
		t.Fatalf("应标 execute：%q", got)
	}
}

// ---------- 端到端 ----------

// 写入 → 计划 → 执行 → 验证 的完整链路。
func TestCheckpointGcEndToEnd(t *testing.T) {
	storeRoot := t.TempDir()
	now := 1_000_000.0
	oldTime := int64(now-200*CheckpointSecondsPerDay) * 1_000_000_000

	// 三个文件：一个被引用、一个孤儿、一个很新
	referenced := strings.Repeat("1", 64)
	orphan := strings.Repeat("2", 64)
	fresh := strings.Repeat("3", 64)

	for _, digest := range []string{referenced, orphan, fresh} {
		path := makeStoreFile(t, storeRoot, digest, 100)
		if digest != fresh {
			_ = os.Chtimes(path, timeAt(oldTime), timeAt(oldTime))
		}
	}

	// 1. 计划
	plan := PlanCheckpointGc(storeRoot, GcPlanInput{
		Referenced:    []string{referenced},
		RetentionDays: 90,
		Now:           now,
	})
	if len(plan.Expired) != 1 {
		t.Fatalf("应只 1 个过期：%v", plan.Expired)
	}
	if plan.Expired[0].Digest != orphan {
		t.Fatalf("过期的应是孤儿：%q", plan.Expired[0].Digest)
	}

	// 2. dry run 不动文件
	dry := ExecuteCheckpointGc(CheckpointGcExecuteInput{
		StoreRoot:     storeRoot,
		Referenced:    []string{referenced},
		RetentionDays: 90,
		DryRun:        true,
		Now:           now,
	})
	if dry.Deleted != 1 || dry.Expired != 1 {
		t.Fatalf("dry run 数字不对：%+v", dry)
	}
	files := IterCheckpointStoreFiles(storeRoot)
	if len(files) != 3 {
		t.Fatalf("dry run 后应还有 3 个：%d", len(files))
	}

	// 3. 执行
	report := ExecuteCheckpointGc(CheckpointGcExecuteInput{
		StoreRoot:     storeRoot,
		Referenced:    []string{referenced},
		RetentionDays: 90,
		DryRun:        false,
		Now:           now,
	})
	if report.Deleted != 1 {
		t.Fatalf("应删 1 个：%d", report.Deleted)
	}

	// 4. 验证
	remaining := IterCheckpointStoreFiles(storeRoot)
	if len(remaining) != 2 {
		t.Fatalf("应剩 2 个：%d", len(remaining))
	}
	for _, file := range remaining {
		if file.Digest == orphan {
			t.Fatal("孤儿应被删")
		}
	}
}

// 补丁的完整生命周期。
func TestCheckpointPatchEndToEnd(t *testing.T) {
	root := t.TempDir()

	// 1. 写两个补丁
	first, _ := PutCheckpointPatch(root, "session/1", []byte("补丁一"))
	second, _ := PutCheckpointPatch(root, "session/1", []byte("补丁二"))

	if first == second {
		t.Fatal("不同内容应有不同摘要")
	}

	// 2. 读回
	if string(GetCheckpointPatch(root, "session/1", first)) != "补丁一" {
		t.Fatal("读取不对")
	}

	// 3. **id 归一后能复用**（斜杠被去掉）
	third, _ := PutCheckpointPatch(root, "session1", []byte("补丁一"))
	if third != first {
		t.Fatal("同内容应同摘要")
	}
}
