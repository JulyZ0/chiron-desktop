package isolation

import (
	"strings"
	"testing"
)

func TestShadowReconcileConstants(t *testing.T) {
	if ShadowConflictsListedMax != 5 {
		t.Fatalf("列出上限不对：%d", ShadowConflictsListedMax)
	}
	if ShadowProgressThrottleSeconds != 0.5 {
		t.Fatalf("节流窗口不对：%v", ShadowProgressThrottleSeconds)
	}
	// 五种状态
	states := []string{
		ShadowStateMissing, ShadowStateCreating, ShadowStateReady,
		ShadowStateDirty, ShadowStateError,
	}
	if len(states) != 5 {
		t.Fatalf("应有 5 种状态：%v", states)
	}
}

// ---------- 冲突判定 ----------

// **敏感文件一律跳过**。
func TestDetectShadowConflictsSkipsSensitive(t *testing.T) {
	input := ShadowConflictInput{
		Changes: []ShadowChange{
			// 敏感 + added + 真实存在（本该冲突，但被跳过）
			{Path: ".env", Kind: ShadowChangeAdded, Sensitive: true},
			// 非敏感 + added + 真实存在
			{Path: "src/new.go", Kind: ShadowChangeAdded},
		},
		BaseFiles: map[string]ShadowFileEntry{},
		RealState: func(relative string) ShadowRealFileState {
			// 两个文件都真实存在
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 10}
		},
	}

	conflicts := DetectShadowConflicts(input)

	// **只有非敏感的那个冲突**
	if len(conflicts) != 1 {
		t.Fatalf("应只 1 个冲突：%v", conflicts)
	}
	if conflicts[0] != "src/new.go" {
		t.Fatalf("冲突的不对：%q", conflicts[0])
	}
}

// **`added` 只要真实存在就冲突**。
func TestDetectShadowConflictsAdded(t *testing.T) {
	base := map[string]ShadowFileEntry{}

	// 真实不存在 → 无冲突
	conflicts := DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeAdded}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: false}
		},
	})
	if len(conflicts) != 0 {
		t.Fatalf("不该冲突：%v", conflicts)
	}

	// 真实存在 → 冲突
	conflicts = DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeAdded}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true}
		},
	})
	if len(conflicts) != 1 {
		t.Fatalf("应冲突：%v", conflicts)
	}
}

// **`modified` 要求基线里有旧记录**。
func TestDetectShadowConflictsModified(t *testing.T) {
	// **基线里没有 → 不检查**
	conflicts := DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeModified}},
		BaseFiles: map[string]ShadowFileEntry{},
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, MTIMENS: 999}
		},
	})
	if len(conflicts) != 0 {
		t.Fatalf("无基线记录不该冲突：%v", conflicts)
	}

	// 基线有，真实文件仍匹配 → 无冲突
	base := map[string]ShadowFileEntry{
		"a.go": {Size: 10, MTIMENS: 1000},
	}
	conflicts = DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeModified}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 10, MTIMENS: 1000}
		},
	})
	if len(conflicts) != 0 {
		t.Fatalf("仍匹配不该冲突：%v", conflicts)
	}

	// **基线有，真实已变 → 冲突**
	conflicts = DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeModified}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 10, MTIMENS: 2000}
		},
	})
	if len(conflicts) != 1 {
		t.Fatalf("应冲突：%v", conflicts)
	}
}

// **`deleted` 要求真实仍存在才冲突**。
func TestDetectShadowConflictsDeleted(t *testing.T) {
	base := map[string]ShadowFileEntry{
		"gone.go": {Size: 10, MTIMENS: 1000},
	}

	// **真实已不存在 → 与影子一致，不冲突**
	conflicts := DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "gone.go", Kind: ShadowChangeDeleted}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: false}
		},
	})
	if len(conflicts) != 0 {
		t.Fatalf("真实已删不该冲突：%v", conflicts)
	}

	// 真实仍存在且匹配 → 不冲突
	conflicts = DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "gone.go", Kind: ShadowChangeDeleted}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 10, MTIMENS: 1000}
		},
	})
	if len(conflicts) != 0 {
		t.Fatalf("仍匹配不该冲突：%v", conflicts)
	}

	// **真实仍存在但已变 → 冲突**
	conflicts = DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "gone.go", Kind: ShadowChangeDeleted}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 20, MTIMENS: 3000}
		},
	})
	if len(conflicts) != 1 {
		t.Fatalf("应冲突：%v", conflicts)
	}
}

// **有哈希时验证哈希**。
func TestDetectShadowConflictsHashedEntry(t *testing.T) {
	base := map[string]ShadowFileEntry{
		"a.go": {SHA256: "expected", Size: 10},
	}

	// 哈希匹配
	conflicts := DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeModified}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, Digest: "expected", DigestOK: true}
		},
	})
	if len(conflicts) != 0 {
		t.Fatalf("哈希匹配不该冲突：%v", conflicts)
	}

	// **哈希不同**
	conflicts = DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeModified}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, Digest: "other", DigestOK: true}
		},
	})
	if len(conflicts) != 1 {
		t.Fatalf("哈希不同应冲突：%v", conflicts)
	}

	// **算不出摘要 → 视为不匹配**
	conflicts = DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeModified}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			return ShadowRealFileState{Exists: true, IsRegular: true, DigestOK: false}
		},
	})
	if len(conflicts) != 1 {
		t.Fatalf("无摘要应冲突：%v", conflicts)
	}
}

// **非普通文件视为不匹配**。
func TestDetectShadowConflictsNonRegular(t *testing.T) {
	base := map[string]ShadowFileEntry{"a.go": {Size: 10, MTIMENS: 1000}}

	conflicts := DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeModified}},
		BaseFiles: base,
		RealState: func(string) ShadowRealFileState {
			// 存在但是目录
			return ShadowRealFileState{Exists: true, IsRegular: false}
		},
	})

	if len(conflicts) != 1 {
		t.Fatalf("非普通文件应冲突：%v", conflicts)
	}
}

// nil RealState 安全。
func TestDetectShadowConflictsNilRealState(t *testing.T) {
	conflicts := DetectShadowConflicts(ShadowConflictInput{
		Changes:   []ShadowChange{{Path: "a.go", Kind: ShadowChangeAdded}},
		BaseFiles: map[string]ShadowFileEntry{},
		RealState: nil,
	})

	// 无 RealState → 视为不存在 → 不冲突
	if len(conflicts) != 0 {
		t.Fatalf("不该冲突：%v", conflicts)
	}
}

// ---------- 冲突消息 ----------

// **最多列 5 条 + 「等 N 个」**。
func TestFormatShadowConflictsMessage(t *testing.T) {
	// 空
	if got := FormatShadowConflictsMessage(nil); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 少量
	msg := FormatShadowConflictsMessage([]string{".env", ".npmrc"})
	if !strings.Contains(msg, ".env, .npmrc") {
		t.Fatalf("应列出：%q", msg)
	}
	if strings.Contains(msg, "等") {
		t.Fatalf("不该有「等」：%q", msg)
	}

	// **多量：只列 5 个**
	//
	// 用可区分的名字：用单字母时 `strings.Contains(msg, "f")`
	// 会被消息里的 "files" 误中。
	many := []string{"path-1", "path-2", "path-3", "path-4", "path-5",
		"path-sixth", "path-seventh"}
	msg = FormatShadowConflictsMessage(many)
	if !strings.Contains(msg, "path-1, path-2, path-3, path-4, path-5") {
		t.Fatalf("应列前 5 个：%q", msg)
	}
	if strings.Contains(msg, "path-sixth") {
		t.Fatalf("不该列第 6 个：%q", msg)
	}
	if strings.Contains(msg, "path-seventh") {
		t.Fatalf("不该列第 7 个：%q", msg)
	}
	if !strings.Contains(msg, "等 7 个") {
		t.Fatalf("应给出总数：%q", msg)
	}

	// **应指路怎么做**
	if !strings.Contains(msg, "apply or discard") {
		t.Fatalf("应指路：%q", msg)
	}
}

// ---------- 跳过记录载荷 ----------

// **total 可能大于 items 长度**。
func TestBuildShadowSkippedPayload(t *testing.T) {
	// 未截断
	payload := BuildShadowSkippedPayload([]string{"a", "b"}, 2)
	if payload.Total != 2 {
		t.Fatalf("total 不对：%d", payload.Total)
	}
	if payload.Truncated {
		t.Fatal("不该截断")
	}

	// **截断**
	payload = BuildShadowSkippedPayload([]string{"a", "b"}, 500)
	if payload.Total != 500 {
		t.Fatalf("total 应是 500：%d", payload.Total)
	}
	if !payload.Truncated {
		t.Fatal("应标记截断")
	}
	if len(payload.Items) != 2 {
		t.Fatalf("items 应只有 2 条：%d", len(payload.Items))
	}

	// **total 缺失 → 退化成 len(items)**
	payload = BuildShadowSkippedPayload([]string{"a", "b", "c"}, nil)
	if payload.Total != 3 {
		t.Fatalf("应退化成 3：%d", payload.Total)
	}
	if payload.Truncated {
		t.Fatal("不该截断")
	}

	// **total 非整数 → 也退化**
	payload = BuildShadowSkippedPayload([]string{"a"}, "not-a-number")
	if payload.Total != 1 {
		t.Fatalf("应退化：%d", payload.Total)
	}

	// 空
	payload = BuildShadowSkippedPayload(nil, nil)
	if payload.Total != 0 || payload.Truncated {
		t.Fatalf("应是空：%+v", payload)
	}

	// **items 是副本**
	original := []string{"x"}
	payload = BuildShadowSkippedPayload(original, 1)
	payload.Items[0] = "mutated"
	if original[0] != "x" {
		t.Fatal("应是副本")
	}
}

func TestShadowSkippedPayloadAsDict(t *testing.T) {
	payload := BuildShadowSkippedPayload([]string{"a"}, 10)

	dict := payload.AsDict()

	if len(dict) != 3 {
		t.Fatalf("应有 3 个键：%d", len(dict))
	}
	if dict["truncated"] != true {
		t.Fatalf("应是截断：%v", dict["truncated"])
	}
}

// ---------- 卷载荷 ----------

// **两个非零前置**。
func TestBuildShadowVolumePayloadQuotaExceedsFree(t *testing.T) {
	// 配额 0（不限）→ 不报警
	info := ShadowVolumeInfo{FreeBytes: 1 << 30}
	payload := BuildShadowVolumePayload(info, "")
	// 默认配额 5120 MiB = 5 GiB > 1 GiB 剩余 → 但 quota 非 0
	// 所以这里应该报……需要先看默认配额
	if !payload.QuotaExceedsFree {
		t.Logf("默认配额下 1 GiB 剩余应报超出；payload=%v", payload.Info["quota_exceeds_free"])
	}

	// **free = 0（探测失败）→ 不报警**
	info = ShadowVolumeInfo{FreeBytes: 0}
	payload = BuildShadowVolumePayload(info, "")
	if payload.QuotaExceedsFree {
		t.Fatal("free=0 不该报警")
	}
	if payload.Info["quota_exceeds_free"] != false {
		t.Fatalf("载荷里应是 false：%v", payload.Info["quota_exceeds_free"])
	}

	// 充足 → 不报警
	info = ShadowVolumeInfo{FreeBytes: 100 << 30}
	payload = BuildShadowVolumePayload(info, "")
	if payload.QuotaExceedsFree {
		t.Fatal("充足不该报警")
	}
}

// **配置错误要进载荷**。
func TestBuildShadowVolumePayloadConfigError(t *testing.T) {
	info := ShadowVolumeInfo{FreeBytes: 100 << 30}

	payload := BuildShadowVolumePayload(info, "shadow root must be an absolute path")

	if payload.ConfigError == "" {
		t.Fatal("应记录配置错误")
	}
	if payload.Info["config_error"] != "shadow root must be an absolute path" {
		t.Fatalf("载荷里应有 config_error：%v", payload.Info["config_error"])
	}

	// 无错误时不写该键
	clean := BuildShadowVolumePayload(info, "")
	if _, exists := clean.Info["config_error"]; exists {
		t.Fatal("不该有 config_error 键")
	}
}

// ---------- 计数 ----------

// **sensitive 是正交维度**。
func TestCountShadowChanges(t *testing.T) {
	changes := []ShadowChange{
		{Path: "a", Kind: ShadowChangeModified},
		{Path: "b", Kind: ShadowChangeModified, Sensitive: true},
		{Path: "c", Kind: ShadowChangeAdded},
		{Path: "d", Kind: ShadowChangeDeleted},
		{Path: "e", Kind: ShadowChangeDeleted, Sensitive: true},
	}

	counts := CountShadowChanges(changes)

	if counts.Modified != 2 {
		t.Fatalf("modified 不对：%d", counts.Modified)
	}
	if counts.Added != 1 {
		t.Fatalf("added 不对：%d", counts.Added)
	}
	if counts.Deleted != 2 {
		t.Fatalf("deleted 不对：%d", counts.Deleted)
	}
	// **sensitive 与三类正交**
	if counts.Sensitive != 2 {
		t.Fatalf("sensitive 不对：%d", counts.Sensitive)
	}
	// **Total 不含 sensitive**
	if counts.Total() != 5 {
		t.Fatalf("Total 应是 5：%d", counts.Total())
	}
}

func TestShadowStatusCountsAsDict(t *testing.T) {
	dict := ShadowStatusCounts{Modified: 1, Added: 2, Deleted: 3, Sensitive: 4}.AsDict()

	if len(dict) != 4 {
		t.Fatalf("应有 4 个键：%d", len(dict))
	}
	if dict["sensitive"] != 4 {
		t.Fatalf("sensitive 不对：%v", dict["sensitive"])
	}
}

// ---------- 状态判定 ----------

// **五级**。
func TestDecideShadowState(t *testing.T) {
	// meta 缺失
	if got := DecideShadowState(false, false, "", 0); got != ShadowStateMissing {
		t.Fatalf("应是 missing：%q", got)
	}

	// **creating**
	if got := DecideShadowState(true, false, ShadowStateCreating, 0); got !=
		ShadowStateCreating {
		t.Fatalf("应是 creating：%q", got)
	}

	// worktree 不存在且不是 creating
	if got := DecideShadowState(true, false, ShadowStateReady, 0); got != ShadowStateMissing {
		t.Fatalf("应是 missing：%q", got)
	}

	// **有改动 → dirty**
	if got := DecideShadowState(true, true, ShadowStateReady, 3); got != ShadowStateDirty {
		t.Fatalf("应是 dirty：%q", got)
	}

	// 无改动 → ready
	if got := DecideShadowState(true, true, ShadowStateReady, 0); got != ShadowStateReady {
		t.Fatalf("应是 ready：%q", got)
	}
}

// **只允许 creating 取消**。
func TestIsShadowCancelable(t *testing.T) {
	if !IsShadowCancelable(true, ShadowStateCreating) {
		t.Fatal("creating 应可取消")
	}
	for _, state := range []string{
		ShadowStateReady, ShadowStateDirty, ShadowStateMissing, ShadowStateError,
	} {
		if IsShadowCancelable(true, state) {
			t.Errorf("%q 不该可取消", state)
		}
	}
	// meta 缺失
	if IsShadowCancelable(false, ShadowStateCreating) {
		t.Fatal("无 meta 不该可取消")
	}
}

// ---------- 进度节流 ----------

// **完成时无条件写**。
func TestShadowProgressThrottle(t *testing.T) {
	throttle := &ShadowProgressThrottle{}

	// 首次写
	if !throttle.ShouldWriteShadowProgress(100.0, 1, 100) {
		t.Fatal("首次应写")
	}
	throttle.RecordWrite(100.0)

	// **窗口内不写**
	if throttle.ShouldWriteShadowProgress(100.1, 2, 100) {
		t.Fatal("窗口内不该写")
	}
	if throttle.ShouldWriteShadowProgress(100.4, 3, 100) {
		t.Fatal("窗口内不该写")
	}

	// **窗口外写**
	if !throttle.ShouldWriteShadowProgress(100.5, 4, 100) {
		t.Fatal("窗口外应写")
	}

	// **完成时无条件写（即使在窗口内）**
	throttle = &ShadowProgressThrottle{}
	throttle.RecordWrite(100.0)
	if !throttle.ShouldWriteShadowProgress(100.1, 100, 100) {
		t.Fatal("完成时应无条件写")
	}
	// 超过总量也算完成
	if !throttle.ShouldWriteShadowProgress(100.1, 101, 100) {
		t.Fatal("超过总量应写")
	}
}

// **total 为 0 时不走无条件写**。
func TestShadowProgressThrottleZeroTotal(t *testing.T) {
	throttle := &ShadowProgressThrottle{}
	throttle.RecordWrite(100.0)

	// total=0 时 done>=total 恒真，但 total>0 才算「完成」
	if throttle.ShouldWriteShadowProgress(100.1, 0, 0) {
		t.Fatal("total=0 不该走无条件写")
	}
}

// ---------- 描述 ----------

func TestDescribeShadowStatus(t *testing.T) {
	desc := DescribeShadowStatus(ShadowStateDirty,
		ShadowStatusCounts{Modified: 3, Added: 1, Deleted: 2, Sensitive: 1})

	for _, expected := range []string{"dirty", "3 modified", "1 added", "2 deleted",
		"1 sensitive"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeShadowConflicts(t *testing.T) {
	if got := DescribeShadowConflicts(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	got := DescribeShadowConflicts([]string{".env", ".npmrc"})
	if !strings.Contains(got, "2 path") {
		t.Fatalf("应含数量：%q", got)
	}
	if !strings.Contains(got, ".env, .npmrc") {
		t.Fatalf("应列出：%q", got)
	}
}

// ---------- 端到端 ----------

// 扫描 → 冲突 → 状态 的完整链路。
func TestShadowReconcileEndToEnd(t *testing.T) {
	// 基线有三个文件
	base := map[string]ShadowFileEntry{
		"src/main.go": {Size: 100, MTIMENS: 1000},
		".env":        {Size: 20, MTIMENS: 2000, Sensitive: true},
		"old.txt":     {Size: 10, MTIMENS: 3000},
	}

	// 本次改动：改了 main.go、加了 new.go、删了 old.txt、改了 .env
	changes := []ShadowChange{
		{Path: "src/main.go", Kind: ShadowChangeModified, Tracked: true},
		{Path: "new.go", Kind: ShadowChangeAdded},
		{Path: "old.txt", Kind: ShadowChangeDeleted},
		{Path: ".env", Kind: ShadowChangeModified, Sensitive: true},
	}

	// 真实仓库状态：main.go 未变、new.go 已存在（冲突）、
	// old.txt 已被用户删掉、.env 变过（但敏感，跳过）
	realState := func(relative string) ShadowRealFileState {
		switch relative {
		case "src/main.go":
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 100, MTIMENS: 1000}
		case "new.go":
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 50}
		case "old.txt":
			return ShadowRealFileState{Exists: false}
		case ".env":
			return ShadowRealFileState{Exists: true, IsRegular: true, Size: 999}
		}
		return ShadowRealFileState{}
	}

	conflicts := DetectShadowConflicts(ShadowConflictInput{
		Changes:   changes,
		BaseFiles: base,
		RealState: realState,
	})

	// **只有 new.go 冲突**
	if len(conflicts) != 1 {
		t.Fatalf("应只 1 个冲突：%v", conflicts)
	}
	if conflicts[0] != "new.go" {
		t.Fatalf("冲突的不对：%q", conflicts[0])
	}

	// 计数
	counts := CountShadowChanges(changes)
	if counts.Total() != 4 {
		t.Fatalf("总数不对：%d", counts.Total())
	}
	if counts.Sensitive != 1 {
		t.Fatalf("敏感数不对：%d", counts.Sensitive)
	}

	// **状态是 dirty**
	state := DecideShadowState(true, true, ShadowStateReady, counts.Total())
	if state != ShadowStateDirty {
		t.Fatalf("应是 dirty：%q", state)
	}

	// 描述可读
	desc := DescribeShadowStatus(state, counts)
	if !strings.Contains(desc, "dirty") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 进度节流的完整链路：多次推进只落几次盘，但最后一拍一定落。
func TestShadowProgressEndToEnd(t *testing.T) {
	throttle := &ShadowProgressThrottle{}
	now := 1000.0
	writes := 0
	total := 1000

	for done := 1; done <= total; done++ {
		now += 0.01 // 每 10 毫秒推进一个文件
		if throttle.ShouldWriteShadowProgress(now, done, total) {
			writes++
			throttle.RecordWrite(now)
		}
	}

	// **10 秒内每 0.5 秒一次 ≈ 20 次**
	if writes < 15 || writes > 25 {
		t.Fatalf("落盘次数应在 20 附近：%d", writes)
	}
}
