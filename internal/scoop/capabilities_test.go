package scoop

import (
	"strings"
	"testing"
)

// 管理页靠 capabilities 决定按钮能不能点：支持的要给真实端点，
// 不支持的要给"缺哪个端点"，否则又会出现点了没反应的按钮。
func TestCapabilitiesCoverImplementedAndMissing(t *testing.T) {
	service := NewService(Config{DataDir: t.TempDir()}, nil, nil, nil)
	caps := service.Capabilities()
	if len(caps) == 0 {
		t.Fatal("capabilities 不能为空")
	}

	for _, key := range []string{
		"list_apps", "search", "install", "uninstall", "update", "buckets",
		"prune_cache", "rescan", "jobs",
		// 这四项曾经是 supported=false + "缺端点"，接线后必须同时具备端点与原因。
		"hold_version", "cleanup_old_versions", "install_log_stream", "remote_search",
	} {
		capability, ok := caps[key]
		if !ok {
			t.Fatalf("缺少已实现能力 %q", key)
		}
		if !capability.Supported {
			t.Fatalf("%q 已接线，应标记 supported（原因：%s）", key, capability.Reason)
		}
		if !strings.Contains(capability.Endpoint, "/v1/system/") {
			t.Fatalf("%q 的端点不具体：%q", key, capability.Endpoint)
		}
	}

	// 新接线的四项都带"边界说明"：UI 靠它告诉用户限制在哪。
	for _, key := range []string{"hold_version", "cleanup_old_versions", "install_log_stream", "remote_search"} {
		if strings.TrimSpace(caps[key].Reason) == "" {
			t.Fatalf("%q 必须给原因（能力边界要写清）", key)
		}
	}
}

// 空列表必须能被解释：没初始化 / bucket 没克隆 都要有 note。
func TestSearchWithNotesExplainsEmptyResult(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Buckets: []BucketSpec{{Name: "main", URL: "https://example.com/main"}}}
	service := NewService(cfg, nil, nil, nil)

	items, notes, err := service.SearchWithNotes(t.Context(), "git")
	if err != nil {
		t.Fatalf("SearchWithNotes: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("items = %+v", items)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "未初始化") && !strings.Contains(joined, "没有可搜索的 bucket") {
		t.Fatalf("空结果必须给原因：%v", notes)
	}

	empty, notes, err := service.SearchWithNotes(t.Context(), "  ")
	if err != nil || len(empty) != 0 {
		t.Fatalf("空搜索词 = %+v, %v", empty, err)
	}
	if len(notes) == 0 {
		t.Fatal("空搜索词也要给提示")
	}
}

// 从未 bootstrap 时 apps 目录不存在：列表应为空而不是整页报错。
func TestSummariesToleratesMissingAppsDir(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	service := NewService(cfg, nil, nil, nil)
	items, notes, err := service.SummariesWithNotes(t.Context())
	if err != nil {
		t.Fatalf("SummariesWithNotes: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("items = %+v", items)
	}
	if len(notes) == 0 {
		t.Fatal("未初始化时应给出说明")
	}
}
