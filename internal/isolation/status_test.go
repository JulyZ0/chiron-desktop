package isolation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLevelExecutable(t *testing.T) {
	ResetProbes()
	t.Cleanup(ResetProbes)

	// none 在哪都能跑。
	if !levelExecutable(LevelNone) {
		t.Fatal("none 档位应该永远可执行")
	}
	// container 还没实现——kiri 未迁移。
	if levelExecutable(LevelContainer) {
		t.Fatal("container 档位在 kiri 迁移完成前应判为不可执行")
	}
}

func TestLevelUnavailableReason(t *testing.T) {
	// 不可执行的档位必须给出原因，否则设置页只能显示一个无法解释的灰按钮。
	if reason := levelUnavailableReason(LevelContainer); reason == "" {
		t.Fatal("container 应给出不可用原因")
	}
	if runtime.GOOS == "windows" {
		if reason := levelUnavailableReason(LevelLowIL); reason == "" {
			t.Fatal("Windows 上 low_il 应给出不可用原因")
		}
	}
}

func TestBuildEgressCapabilityCooperative(t *testing.T) {
	decision := IsolationDecision{Requested: LevelLowIL, Effective: LevelLowIL}
	got := BuildEgressCapability(decision)

	if got.Level != "cooperative" {
		t.Fatalf("非 container 档位应为 cooperative，实际 %s", got.Level)
	}
	if got.Limitation == "" {
		t.Fatal("cooperative 模式必须说明局限（直接 socket 不受限）")
	}
	if !strings.Contains(got.Limitation, "socket") {
		t.Fatalf("局限说明应明确指出 socket 不受限，实际 %q", got.Limitation)
	}
	if got.EffectiveIsolation != "low_il" {
		t.Fatalf("effective_isolation 应为 low_il，实际 %s", got.EffectiveIsolation)
	}
}

func TestBuildEgressCapabilityEnforced(t *testing.T) {
	// container 档位：真隔离，不该带 limitation。
	decision := IsolationDecision{Requested: LevelContainer, Effective: LevelContainer}
	got := BuildEgressCapability(decision)
	if got.Level != "enforced" {
		t.Fatalf("container 档位应为 enforced，实际 %s", got.Level)
	}
	if got.Limitation != "" {
		t.Fatal("enforced 模式不该有局限说明")
	}
}

func TestStatusShape(t *testing.T) {
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(func() {
		ResetLevelForTest()
		ResetProbes()
	})

	report, err := Status()
	if err != nil {
		// 配置写错时会返回 error 但仍给出报告
		t.Logf("Status 返回 error（配置问题）：%v", err)
	}

	if report.Requested == "" || report.Effective == "" {
		t.Fatalf("requested/effective 不能为空：%+v", report)
	}
	if report.Floor != string(FloorLevel) {
		t.Fatalf("floor 应为 %s，实际 %s", FloorLevel, report.Floor)
	}
	// 三个 slice 必须是空数组而不是 nil：前端按数组渲染，null 会炸。
	if report.Reasons == nil || report.Selectable == nil || report.AcknowledgeRequired == nil {
		t.Fatalf("slice 字段不应为 nil：reasons=%v selectable=%v ack=%v",
			report.Reasons, report.Selectable, report.AcknowledgeRequired)
	}
	if !report.Capabilities.IsWindows && runtime.GOOS == "windows" {
		t.Fatal("Windows 上 capabilities 应标记为 true")
	}
	if report.Container.Supported {
		t.Fatal("kiri 未迁移前 container 不应标记为可用")
	}
	if report.Container.Reason == "" {
		t.Fatal("container 不可用必须给原因")
	}
}

func TestStatusJSONKeys(t *testing.T) {
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(ResetLevelForTest)

	report, _ := Status()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	// 这些键是前端契约，改名等于破坏设置页。
	for _, key := range []string{
		"requested", "effective", "degraded", "floor", "below_floor",
		"user_selected", "reasons", "downgrade_allowed", "selectable",
		"acknowledge_required", "unavailable_reasons", "capabilities",
		"container", "egress",
	} {
		if !strings.Contains(string(raw), `"`+key+`"`) {
			t.Errorf("状态 JSON 缺少键 %q", key)
		}
	}
}

// acknowledge_required 只应包含低于 job 档的档位。
func TestStatusAcknowledgeRequiredOnlyLoose(t *testing.T) {
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(func() {
		ResetLevelForTest()
		ResetProbes()
	})

	report, _ := Status()
	for _, name := range report.AcknowledgeRequired {
		level := Level(name)
		if level.Rank() >= LevelJob.Rank() {
			t.Fatalf("%s 不需要确认，不该出现在 acknowledge_required 里", name)
		}
	}
	// selectable 与 acknowledge_required 必须是子集关系。
	selectable := map[string]struct{}{}
	for _, name := range report.Selectable {
		selectable[name] = struct{}{}
	}
	for _, name := range report.AcknowledgeRequired {
		if _, ok := selectable[name]; !ok {
			t.Fatalf("%s 在 acknowledge_required 里但不在 selectable 里", name)
		}
	}
}

// unavailable_reasons 的键必须都不是可选项。
func TestStatusUnavailableReasonsDisjoint(t *testing.T) {
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(func() {
		ResetLevelForTest()
		ResetProbes()
	})

	report, _ := Status()
	selectable := map[string]struct{}{}
	for _, name := range report.Selectable {
		selectable[name] = struct{}{}
	}
	for name := range report.UnavailableReasons {
		if _, ok := selectable[name]; ok {
			t.Fatalf("%s 同时在 selectable 和 unavailable_reasons 里", name)
		}
	}
}

func TestRevokeAllRestoresMediumIntegrity(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("完整性标签只在 Windows 上")
	}
	ResetWorkspaceLabelsForTest()
	t.Cleanup(ResetWorkspaceLabelsForTest)

	dir := filepath.Join(t.TempDir(), "sandbox-ws")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := EnsureWorkspaceLowLabel(dir); err != nil {
		t.Skipf("打标失败（环境）：%v", err)
	}
	if !WorkspaceLabeled(dir) {
		t.Fatal("打标后应记入集合")
	}

	result := RevokeAll(dir)
	if len(result.IntegrityLabels) == 0 {
		t.Fatal("应报告一条完整性标签恢复记录")
	}
	entry := result.IntegrityLabels[0]
	if entry.RestoredTo != "medium" {
		t.Fatalf("应恢复成 medium，实际 %s", entry.RestoredTo)
	}
	if WorkspaceLabeled(dir) {
		t.Fatal("撤销后应从已打标集合里移除")
	}
}

func TestRevokeAllWithoutWorkspace(t *testing.T) {
	// workspace 为空时不该 panic，也不该去动任何路径。
	result := RevokeAll("")
	if result.PathGrants == nil || result.IntegrityLabels == nil {
		t.Fatal("两个 slice 都应是空数组而不是 nil")
	}
}
