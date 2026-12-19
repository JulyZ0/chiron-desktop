package scoop

import (
	"os"
	"path/filepath"
	"testing"
)

// mkApp 在临时 Scoop 根下造一个已安装版本，返回版本目录。
func mkApp(t *testing.T, cfg Config, app, version string, sizeBytes int) string {
	t.Helper()
	root := filepath.Join(cfg.AppsDir(), app, version)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("建目录 %s: %v", root, err)
	}
	// 用 manifest.json 占位，顺便撑出可统计的体积。
	payload := make([]byte, sizeBytes)
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), payload, 0o644); err != nil {
		t.Fatalf("写 manifest: %v", err)
	}
	return root
}

// 当前版本必须留在清单里做对照，但不能计入回收量。
func TestCleanupPlanExcludesCurrentFromFreed(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	service := NewService(cfg, nil, nil, nil)
	mkApp(t, cfg, "nodejs", "18.0.0", 100)
	currentRoot := mkApp(t, cfg, "nodejs", "20.0.0", 200)

	plan, err := service.CleanupPlan(t.Context())
	if err != nil {
		t.Fatalf("CleanupPlan: %v", err)
	}
	if len(plan.Skipped) != 0 {
		t.Fatalf("没有绑定，不该跳过任何应用：%v", plan.Skipped)
	}
	if len(plan.Candidates) != 2 {
		t.Fatalf("应列出当前版本+旧版本共 2 条，实际 %d：%+v", len(plan.Candidates), plan.Candidates)
	}
	if plan.FreedBytes != 100 {
		t.Fatalf("回收量应只算旧版本（100），实际 %d", plan.FreedBytes)
	}
	var currentCount int
	for _, candidate := range plan.Candidates {
		if candidate.Current {
			currentCount++
			if candidate.Version != "20.0.0" {
				t.Fatalf("当前版本判断错误：%s", candidate.Version)
			}
		}
	}
	if currentCount != 1 {
		t.Fatalf("当前版本应恰好 1 个，实际 %d", currentCount)
	}
	if _, err := os.Stat(currentRoot); err != nil {
		t.Fatalf("dry-run 不该动磁盘：%v", err)
	}
}

// 被 hold 的旧版本要单列进 Kept，且不计入回收量。
func TestCleanupPlanKeepsHeldVersion(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	service := NewService(cfg, nil, nil, nil)
	mkApp(t, cfg, "git", "2.40.0", 50)
	heldRoot := mkApp(t, cfg, "git", "2.41.0", 70)
	mkApp(t, cfg, "git", "2.42.0", 90)
	if err := os.WriteFile(filepath.Join(heldRoot, holdMarkerName), nil, 0o644); err != nil {
		t.Fatalf("写 hold 标记: %v", err)
	}

	plan, err := service.CleanupPlan(t.Context())
	if err != nil {
		t.Fatalf("CleanupPlan: %v", err)
	}
	if _, ok := plan.Kept["git@2.41.0"]; !ok {
		t.Fatalf("被 hold 的版本应进 Kept：%v", plan.Kept)
	}
	if plan.FreedBytes != 50 {
		t.Fatalf("回收量应排除当前版(90)与被 hold 版(70)，实际 %d", plan.FreedBytes)
	}
	if len(plan.Notes) == 0 {
		t.Fatal("有 Kept 时必须给说明")
	}
}

// 绑定中的旧版本必须让整个应用跳过——scoop cleanup 无法只跳过单个版本。
func TestBoundSkipReason(t *testing.T) {
	bound := []VersionCandidate{
		{App: "nodejs", Version: "20.0.0", Current: true},
		{App: "nodejs", Version: "18.0.0", Bound: 2},
	}
	if reason := boundSkipReason(bound); reason == "" {
		t.Fatal("旧版本被绑定时必须给出跳过原因")
	}

	// 当前版本被绑定不算：cleanup 本来就不动当前版本。
	currentBound := []VersionCandidate{
		{App: "nodejs", Version: "20.0.0", Current: true, Bound: 3},
	}
	if reason := boundSkipReason(currentBound); reason != "" {
		t.Fatalf("当前版本被绑定不该跳过整个应用：%s", reason)
	}

	none := []VersionCandidate{{App: "git", Version: "2.40.0"}}
	if reason := boundSkipReason(none); reason != "" {
		t.Fatalf("无绑定不该跳过：%s", reason)
	}
}

// diffRemoved 只报告"执行前有、执行后没了"的非当前版本。
func TestDiffRemoved(t *testing.T) {
	before := []VersionCandidate{
		{App: "git", Version: "2.40.0"},
		{App: "git", Version: "2.42.0", Current: true},
		{App: "git", Version: "2.41.0", Held: true},
		{App: "nodejs", Version: "18.0.0"},
	}
	after := []VersionCandidate{
		{App: "git", Version: "2.42.0", Current: true},
		{App: "nodejs", Version: "18.0.0"},
	}

	removed := diffRemoved(before, after, nil, "")
	if len(removed) != 1 {
		t.Fatalf("应只报告被删的 git@2.40.0，实际 %+v", removed)
	}
	if removed[0].App != "git" || removed[0].Version != "2.40.0" {
		t.Fatalf("报告了错误的版本：%+v", removed[0])
	}

	// 指定 app 时只报该应用。
	if got := diffRemoved(before, after, nil, "nodejs"); len(got) != 0 {
		t.Fatalf("nodejs@18 还在，不该报删除：%+v", got)
	}
	// 当前版本与被 hold 的版本永远不算"被删"。
	for _, candidate := range diffRemoved(before, nil, nil, "") {
		if candidate.Current || candidate.Held {
			t.Fatalf("不该把当前/冻结版本报成已删除：%+v", candidate)
		}
	}
	// 执行后新出现绑定的应用会整应用跳过（候选清单里没有它），
	// 但目录还在，不能算作删除。
	skipped := map[string]string{"nodejs": "仍被 1 个 workspace 绑定"}
	if got := diffRemoved(before, after, skipped, ""); len(got) != 1 || got[0].App != "git" {
		t.Fatalf("跳过的应用不该被报成删除：%+v", got)
	}
}

// heldVersions 直接读磁盘标记，不依赖任何缓存。
func TestHeldVersionsReadsMarker(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	service := NewService(cfg, nil, nil, nil)
	heldRoot := mkApp(t, cfg, "python", "3.12.0", 10)
	mkApp(t, cfg, "python", "3.11.0", 10)
	if err := os.WriteFile(filepath.Join(heldRoot, holdMarkerName), nil, 0o644); err != nil {
		t.Fatalf("写 hold 标记: %v", err)
	}

	held := service.heldVersions("python")
	if len(held) != 1 || held[0] != "3.12.0" {
		t.Fatalf("应只识别 3.12.0，实际 %v", held)
	}
	if got := service.heldVersions("不存在的应用"); len(got) != 0 {
		t.Fatalf("不存在的应用应返回空：%v", got)
	}
}

// 未初始化时不该报错，只说明"还没装东西"。
func TestCleanupPlanToleratesMissingAppsDir(t *testing.T) {
	service := NewService(Config{DataDir: t.TempDir()}, nil, nil, nil)
	plan, err := service.CleanupPlan(t.Context())
	if err != nil {
		t.Fatalf("CleanupPlan: %v", err)
	}
	if len(plan.Candidates) != 0 {
		t.Fatalf("不该有候选：%+v", plan.Candidates)
	}
	if len(plan.Notes) == 0 {
		t.Fatal("空结果必须给说明")
	}
}
