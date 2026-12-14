package scoop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 只接受 github.com 上的仓库：远端索引搜索不是通用出站请求代理。
func TestParseGitHubRepo(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		wantOwner string
		wantRepo  string
		wantOK    bool
	}{
		{"官方 main", "https://github.com/ScoopInstaller/Main", "ScoopInstaller", "Main", true},
		{"带 .git 后缀", "https://github.com/ScoopInstaller/Extras.git", "ScoopInstaller", "Extras", true},
		{"尾部斜杠", "https://github.com/ScoopInstaller/Versions/", "ScoopInstaller", "Versions", true},
		{"非 github 主机", "https://gitlab.com/foo/bar", "", "", false},
		{"内网地址", "http://127.0.0.1:8080/a/b", "", "", false},
		{"没有仓库段", "https://github.com/onlyowner", "", "", false},
		{"路径注入", "https://github.com/foo/..%2Fbar", "", "", false},
		{"空地址", "", "", "", false},
		{"非 http 协议", "file:///c:/scoop/buckets", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			owner, repo, ok := parseGitHubRepo(tc.url)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v，期望 %v", ok, tc.wantOK)
			}
			if owner != tc.wantOwner || repo != tc.wantRepo {
				t.Fatalf("得到 %s/%s，期望 %s/%s", owner, repo, tc.wantOwner, tc.wantRepo)
			}
		})
	}
}

// fakeGitHub 模拟 repos + trees 两个端点，并统计请求次数（用于验证缓存）。
func fakeGitHub(t *testing.T, calls *int32, names []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		switch {
		case r.URL.Path == "/repos/ScoopInstaller/Main":
			_ = json.NewEncoder(w).Encode(map[string]any{"default_branch": "master"})
		case r.URL.Path == "/repos/ScoopInstaller/Main/git/trees/master":
			tree := make([]map[string]string, 0, len(names)+1)
			// 非 bucket 路径与目录项都必须被过滤掉。
			tree = append(tree, map[string]string{"path": "README.md", "type": "blob"})
			tree = append(tree, map[string]string{"path": "bucket/sub", "type": "tree"})
			for _, name := range names {
				tree = append(tree, map[string]string{"path": "bucket/" + name + ".json", "type": "blob"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": tree})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

// 远端搜索能拿到未克隆 bucket 的 manifest，并且第二次命中缓存。
func TestRemoteSearchFetchesAndCaches(t *testing.T) {
	var calls int32
	server := fakeGitHub(t, &calls, []string{"git", "nodejs", "python"})
	defer server.Close()

	cfg := Config{
		DataDir: t.TempDir(),
		Buckets: []BucketSpec{{Name: "main", URL: "https://github.com/ScoopInstaller/Main"}},
	}
	service := NewService(cfg, nil, nil, nil)
	service.RemoteIndex = RemoteIndexConfig{BaseURL: server.URL, Client: server.Client(), TTL: time.Minute}

	items, notes, err := service.RemoteSearch(t.Context(), "git")
	if err != nil {
		t.Fatalf("RemoteSearch: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("应命中 1 个（git），实际 %d：%+v；notes=%v", len(items), items, notes)
	}
	if items[0].Name != "git" || items[0].Status != "remote" {
		t.Fatalf("结果形状不对：%+v", items[0])
	}
	firstCalls := atomic.LoadInt32(&calls)
	if firstCalls == 0 {
		t.Fatal("应该真的请求了远端")
	}

	// 第二次同 TTL 内必须命中缓存，不再发请求。
	if _, _, err := service.RemoteSearch(t.Context(), "node"); err != nil {
		t.Fatalf("第二次 RemoteSearch: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != firstCalls {
		t.Fatalf("缓存未生效：请求数 %d → %d", firstCalls, got)
	}
}

// 非 github 的 bucket 不能静默跳过，必须给原因。
func TestRemoteSearchNotesNonGitHubBucket(t *testing.T) {
	cfg := Config{
		DataDir: t.TempDir(),
		Buckets: []BucketSpec{{Name: "internal", URL: "https://git.example.com/team/bucket"}},
	}
	service := NewService(cfg, nil, nil, nil)

	items, notes, err := service.RemoteSearch(t.Context(), "git")
	if err != nil {
		t.Fatalf("RemoteSearch: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("不该有结果：%+v", items)
	}
	joined := ""
	for _, note := range notes {
		joined += note + "\n"
	}
	if !contains(joined, "不是 github.com 仓库") {
		t.Fatalf("必须说明跳过原因：%v", notes)
	}
}

// 远端不可用（404/网络错误）时要降级成 notes，而不是把整个搜索做成 500。
func TestRemoteSearchDegradesOnUpstreamError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	cfg := Config{
		DataDir: t.TempDir(),
		Buckets: []BucketSpec{{Name: "main", URL: "https://github.com/ScoopInstaller/Main"}},
	}
	service := NewService(cfg, nil, nil, nil)
	service.RemoteIndex = RemoteIndexConfig{BaseURL: server.URL, Client: server.Client()}

	items, notes, err := service.RemoteSearch(t.Context(), "git")
	if err != nil {
		t.Fatalf("上游故障不该让搜索失败：%v", err)
	}
	if len(items) != 0 {
		t.Fatalf("不该有结果：%+v", items)
	}
	joined := ""
	for _, note := range notes {
		joined += note + "\n"
	}
	if !contains(joined, "远端索引不可用") {
		t.Fatalf("必须说明降级原因：%v", notes)
	}
}

// 空搜索词直接给提示，不发请求。
func TestRemoteSearchEmptyQuery(t *testing.T) {
	var calls int32
	server := fakeGitHub(t, &calls, []string{"git"})
	defer server.Close()

	service := NewService(Config{DataDir: t.TempDir()}, nil, nil, nil)
	service.RemoteIndex = RemoteIndexConfig{BaseURL: server.URL, Client: server.Client()}

	items, notes, err := service.RemoteSearch(t.Context(), "   ")
	if err != nil || len(items) != 0 {
		t.Fatalf("空搜索词 = %+v, %v", items, err)
	}
	if len(notes) == 0 {
		t.Fatal("空搜索词必须给提示")
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("空搜索词不该发起远端请求")
	}
}

func contains(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}
