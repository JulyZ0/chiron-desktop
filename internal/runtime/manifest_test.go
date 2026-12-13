package runtime

import (
	"strings"
	"testing"
)

const testSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestParseIndexValid(t *testing.T) {
	index, err := ParseIndex([]byte(`{
		"schema": 1,
		"base_url": "https://example.com/releases",
		"runtimes": [{
			"kind": "node",
			"version": "26.15.0",
			"platform": "windows-x86_64",
			"file": "runtimes/node/node.zip",
			"sha256": "` + testSHA + `",
			"size_bytes": 123,
			"root": "node-v26.15.0-win-x64",
			"entry": "node.exe",
			"path_dirs": ["."],
			"env": {"NODE_PATH": "{root}"}
		}]
	}`))
	if err != nil {
		t.Fatalf("ParseIndex: %v", err)
	}
	record, ok := index.Find("node", "26.15.0")
	if !ok {
		t.Fatal("未找到 node")
	}
	if got := record.EntryPath(`C:\runtimes\node`); !strings.HasSuffix(got, `node-v26.15.0-win-x64\node.exe`) {
		t.Fatalf("EntryPath = %q", got)
	}
	if got := record.EnvFor(`C:\runtimes\node`)["NODE_PATH"]; got != `C:\runtimes\node\node-v26.15.0-win-x64` {
		t.Fatalf("EnvFor = %q", got)
	}
	url, err := index.DownloadURL(record)
	if err != nil {
		t.Fatalf("DownloadURL: %v", err)
	}
	if url != "https://example.com/releases/runtimes/node/node.zip" {
		t.Fatalf("DownloadURL = %q", url)
	}
}

func TestParseIndexRejectsMissingSHA(t *testing.T) {
	_, err := ParseIndex([]byte(`{
		"schema": 1,
		"runtimes": [{"kind":"node","version":"1","platform":"windows-x86_64",
			"file":"a.zip","sha256":"","entry":"node.exe"}]
	}`))
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("缺 sha256 应被拒绝，实际 %v", err)
	}
}

func TestParseIndexRejectsTraversal(t *testing.T) {
	for _, entry := range []string{"../node.exe", "C:/node.exe", "bin/../../node.exe"} {
		_, err := ParseIndex([]byte(`{
			"schema": 1,
			"runtimes": [{"kind":"node","version":"1","platform":"windows-x86_64",
				"file":"a.zip","sha256":"` + testSHA + `","entry":"` + entry + `"}]
		}`))
		if err == nil {
			t.Fatalf("entry %q 应被拒绝", entry)
		}
	}
}

func TestParseIndexRejectsDuplicate(t *testing.T) {
	record := `{"kind":"node","version":"1","platform":"windows-x86_64","file":"a.zip","sha256":"` + testSHA + `","entry":"node.exe"}`
	_, err := ParseIndex([]byte(`{"schema":1,"runtimes":[` + record + `,` + record + `]}`))
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复条目应被拒绝，实际 %v", err)
	}
}

func TestBuildCatalogMergesInstalledAndPolicy(t *testing.T) {
	index := Index{Runtimes: []Record{
		{Kind: "node", Version: "26.15.0", Platform: "windows-x86_64", Name: "Node"},
		{Kind: "python", Version: "3.15.3", Platform: "windows-x86_64"},
	}}
	installed := []InstalledSummary{{
		ID: "id-1", Kind: "node", Version: "26.15.0", Platform: "windows-x86_64",
		Status: "verified", SizeOnDiskBytes: 100, BoundScopes: []string{"workspace:ws-1"},
	}}
	entries := BuildCatalog(index, installed, map[string]string{"node@26.15.0": "denied"})
	if len(entries) != 2 {
		t.Fatalf("entries = %d", len(entries))
	}
	byKind := map[string]CatalogEntry{}
	for _, entry := range entries {
		byKind[entry.Kind] = entry
	}
	if got := byKind["node"]; got.Status != "verified" || got.ID != "id-1" || got.Policy != "denied" {
		t.Fatalf("node = %+v", got)
	}
	if got := byKind["python"]; got.Status != "available" {
		t.Fatalf("python = %+v", got)
	}
}

func TestBuildCatalogKeepsUnlistedInstalls(t *testing.T) {
	entries := BuildCatalog(Index{}, []InstalledSummary{{
		ID: "old", Kind: "go", Version: "1.27.5", Platform: "windows-x86_64", Status: "broken",
	}}, nil)
	if len(entries) != 1 || entries[0].ID != "old" || entries[0].Status != "broken" {
		t.Fatalf("entries = %+v", entries)
	}
}
