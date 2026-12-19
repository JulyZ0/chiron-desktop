package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// 回归：发布附件是扁平的（GitHub Release 把 runtimes/node/x.zip 变成 x.zip），
// 而 index.json 里的 file 保留相对目录。旧实现只拼 base_url+file，必然 404，
// 于是"装不上却看不出为什么"。
func TestInstallFallsBackToFlatAssetName(t *testing.T) {
	dataDir := t.TempDir()
	archive := filepath.Join(t.TempDir(), "node.zip")
	digest := writeZip(t, archive, map[string]string{"pkg/bin/tool.exe": "fake"})

	var hits []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		if r.URL.Path == "/node.zip" {
			http.ServeFile(w, r, archive)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	index := Index{
		BaseURL: server.URL,
		Runtimes: []Record{{
			Kind: "node", Version: "1.0.0", Platform: DefaultPlatform,
			File: "runtimes/node/node.zip", SHA256: digest,
			Root: "pkg", Entry: "bin/tool.exe", PathDirs: []string{"bin"},
			Source: "https://upstream.invalid/node.zip",
		}},
	}
	service := NewService(newMemStore(), index, dataDir)
	install, err := service.Install(context.Background(), "node", "1.0.0")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if install.SourceURL != server.URL+"/node.zip" {
		t.Fatalf("source_url = %q，应记录真正生效的地址", install.SourceURL)
	}
	if len(hits) < 2 || !strings.Contains(strings.Join(hits, ","), "/runtimes/node/node.zip") {
		t.Fatalf("应先试目录形式再回落：%v", hits)
	}
	if _, err := filepath.Abs(install.EntryPath); err != nil {
		t.Fatal(err)
	}
}

// 候选顺序：目录形式 → 文件名形式 → 上游 zip。
func TestDownloadCandidatesOrder(t *testing.T) {
	index := Index{BaseURL: "https://example.com/download/V1"}
	record := Record{
		Kind: "python", Version: "3.15.3", Platform: DefaultPlatform,
		File:   "runtimes/python/cpython.zip",
		Source: "https://upstream.example/cpython.tar.gz",
	}
	candidates, err := index.DownloadCandidates(record)
	if err != nil {
		t.Fatalf("DownloadCandidates: %v", err)
	}
	want := []string{
		"https://example.com/download/V1/runtimes/python/cpython.zip",
		"https://example.com/download/V1/cpython.zip",
	}
	if len(candidates) != len(want) {
		t.Fatalf("candidates = %v", candidates)
	}
	for i := range want {
		if candidates[i] != want[i] {
			t.Fatalf("candidates[%d] = %q，期望 %q", i, candidates[i], want[i])
		}
	}

	// 上游非 zip 不能当候选：本实现只解 zip。
	record.Source = "https://upstream.example/cpython.zip"
	candidates, err = index.DownloadCandidates(record)
	if err != nil {
		t.Fatalf("DownloadCandidates: %v", err)
	}
	if candidates[len(candidates)-1] != record.Source {
		t.Fatalf("zip 上游应作为最后候选：%v", candidates)
	}
}

// 没有 base_url 时只能走 source；也不是 zip 时必须明确报错，而不是静默装空。
func TestDownloadCandidatesWithoutBaseURL(t *testing.T) {
	index := Index{}
	if _, err := index.DownloadCandidates(Record{File: "x.zip"}); err == nil {
		t.Fatal("缺 base_url 且缺 source 必须报错")
	}
	candidates, err := index.DownloadCandidates(Record{File: "x.zip", Source: "https://example.com/x.zip"})
	if err != nil || len(candidates) != 1 || candidates[0] != "https://example.com/x.zip" {
		t.Fatalf("candidates = %v, %v", candidates, err)
	}
}
