package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeZip(t *testing.T, file string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for name, content := range files {
		writer, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeTarGz(t *testing.T, file string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func readZip(t *testing.T, file string) map[string]string {
	t.Helper()
	reader, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	out := map[string]string{}
	for _, f := range reader.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
}

func TestTarGzToZipKeepsTree(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "python.tar.gz")
	dst := filepath.Join(dir, "python.zip")
	writeTarGz(t, src, map[string]string{
		"python/python.exe":      "MZ-python",
		"python/Scripts/pip.exe": "MZ-pip",
		"python/Lib/os.py":       "print('os')",
	})

	if err := tarGzToZip(src, dst, "python", "python.exe"); err != nil {
		t.Fatalf("tarGzToZip: %v", err)
	}
	files := readZip(t, dst)
	for _, name := range []string{"python/python.exe", "python/Scripts/pip.exe", "python/Lib/os.py"} {
		if _, ok := files[name]; !ok {
			t.Fatalf("zip 缺少 %s，实际条目：%v", name, files)
		}
	}
	if files["python/python.exe"] != "MZ-python" {
		t.Fatalf("内容不一致：%q", files["python/python.exe"])
	}
}

func TestTarGzToZipRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "evil.tar.gz")
	dst := filepath.Join(dir, "evil.zip")
	writeTarGz(t, src, map[string]string{"../evil.exe": "x"})

	if err := tarGzToZip(src, dst, "", "evil.exe"); err == nil {
		t.Fatal("越界路径应被拒绝")
	}
}

func TestSingleFileToZip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "pnpm-win-x64.exe")
	dst := filepath.Join(dir, "pnpm.zip")
	if err := os.WriteFile(src, []byte("MZ-pnpm"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := singleFileToZip(src, dst, "pnpm.exe"); err != nil {
		t.Fatalf("singleFileToZip: %v", err)
	}
	if got := readZip(t, dst)["pnpm.exe"]; got != "MZ-pnpm" {
		t.Fatalf("pnpm.exe 内容不一致：%q", got)
	}
}

// 下载路径的临时文件统一叫 *.zip.download；convert 必须按清单的 source URL
// 判断来源格式，否则 tar.gz / exe 会被原样复制成 zip，最后报 "not a valid zip"。
func TestMaterializeFetchConvertsUpstreamFormats(t *testing.T) {
	dir := t.TempDir()
	writeTarGz(t, filepath.Join(dir, "upstream.tar.gz"), map[string]string{
		"python/python.exe": "MZ-python",
	})
	if err := os.WriteFile(filepath.Join(dir, "pnpm-win-x64.exe"), []byte("MZ-pnpm"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()

	vendor := filepath.Join(dir, "vendor")
	cases := []struct {
		item manifestEntry
		want string
		body string
	}{
		{
			item: manifestEntry{
				Kind: "python", Version: "3.15.3",
				Source: srv.URL + "/upstream.tar.gz",
				File:   "runtimes/python/python.zip",
				Root:   "python", Entry: "python.exe",
			},
			want: "python/python.exe",
			body: "MZ-python",
		},
		{
			item: manifestEntry{
				Kind: "node", Name: "pnpm", Version: "9.12.3",
				Source: srv.URL + "/pnpm-win-x64.exe",
				File:   "runtimes/components/pnpm/pnpm.zip",
				Entry:  "pnpm.exe",
			},
			want: "pnpm.exe",
			body: "MZ-pnpm",
		},
	}
	for _, tc := range cases {
		rec, err := materialize(tc.item, vendor, true)
		if err != nil {
			t.Fatalf("%s: materialize: %v", displayName(tc.item), err)
		}
		if rec.SizeBytes == 0 || len(rec.SHA256) != 64 {
			t.Fatalf("%s: 记录不完整: %+v", displayName(tc.item), rec)
		}
		target := filepath.Join(vendor, filepath.FromSlash(tc.item.File))
		if got := readZip(t, target)[tc.want]; got != tc.body {
			t.Fatalf("%s: %s 内容不一致: %q", displayName(tc.item), tc.want, got)
		}
	}
}

func TestMaterializeOfflineWritesRecord(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor")
	writeZip(t, filepath.Join(vendor, "runtimes", "node", "node.zip"), map[string]string{"node.exe": "MZ-node"})

	item := manifestEntry{
		Kind:    "node",
		Version: "1.2.3",
		Source:  "https://example.invalid/node.zip",
		File:    "runtimes/node/node.zip",
		Entry:   "node.exe",
		LTS:     true,
	}
	rec, err := materialize(item, vendor, false)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	sum, size, err := hashFile(filepath.Join(vendor, "runtimes", "node", "node.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if rec.SHA256 != sum || rec.SizeBytes != size || size == 0 {
		t.Fatalf("记录与文件不符：%+v（want sha=%s size=%d）", rec, sum, size)
	}
	if rec.Platform != "windows-x86_64" || len(rec.PathDirs) != 1 || rec.PathDirs[0] != "." {
		t.Fatalf("默认字段不对：%+v", rec)
	}
	if !rec.LTS {
		t.Fatal("lts 应保留")
	}
}

func TestMaterializeRejectsMissingEntry(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor")
	writeZip(t, filepath.Join(vendor, "runtimes", "node", "node.zip"), map[string]string{"other.exe": "x"})

	_, err := materialize(manifestEntry{
		Kind: "node", Version: "1.2.3", Source: "https://example.invalid/node.zip",
		File: "runtimes/node/node.zip", Entry: "node.exe",
	}, vendor, false)
	if err == nil {
		t.Fatal("entry 不存在时应失败")
	}
}

func TestRunWritesIndex(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor")
	writeZip(t, filepath.Join(vendor, "runtimes", "node", "node.zip"), map[string]string{"node.exe": "MZ-node"})

	manifestFile := filepath.Join(dir, "manifest.yaml")
	manifestText := `schema: 1
runtimes:
  - kind: node
    version: "1.2.3"
    platform: windows-x86_64
    source: https://example.invalid/node.zip
    file: runtimes/node/node.zip
    root: ""
    entry: node.exe
    path_dirs: ["."]
    lts: true
`
	if err := os.WriteFile(manifestFile, []byte(manifestText), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out", "index.json")
	opt := options{manifest: manifestFile, vendorDir: vendor, out: out, baseURL: "https://example.invalid/releases/tag/v1"}
	if err := run(opt); err != nil {
		t.Fatalf("run: %v", err)
	}

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var idx index
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatal(err)
	}
	if idx.Schema != 1 || idx.BaseURL != opt.baseURL {
		t.Fatalf("index 头不对：%+v", idx)
	}
	if len(idx.Runtimes) != 1 {
		t.Fatalf("应有 1 条记录，实际 %d", len(idx.Runtimes))
	}
	rec := idx.Runtimes[0]
	if rec.File != "runtimes/node/node.zip" || len(rec.SHA256) != 64 || rec.SizeBytes == 0 {
		t.Fatalf("记录不完整：%+v", rec)
	}
	if !strings.HasSuffix(string(raw), "\n") {
		t.Fatal("index.json 应以换行结尾")
	}
}

func TestRunOnlyFilters(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor")
	writeZip(t, filepath.Join(vendor, "runtimes", "node", "node.zip"), map[string]string{"node.exe": "x"})
	writeZip(t, filepath.Join(vendor, "runtimes", "uv", "uv.zip"), map[string]string{"uv.exe": "x"})

	manifestFile := filepath.Join(dir, "manifest.yaml")
	manifestText := `schema: 1
runtimes:
  - kind: node
    version: "1"
    source: https://example.invalid/node.zip
    file: runtimes/node/node.zip
    entry: node.exe
  - kind: uv
    version: "2"
    source: https://example.invalid/uv.zip
    file: runtimes/uv/uv.zip
    entry: uv.exe
`
	if err := os.WriteFile(manifestFile, []byte(manifestText), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "index.json")
	if err := run(options{manifest: manifestFile, vendorDir: vendor, out: out, only: "uv"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var idx index
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatal(err)
	}
	if len(idx.Runtimes) != 1 || idx.Runtimes[0].Kind != "uv" {
		t.Fatalf("-only 过滤失败：%+v", idx.Runtimes)
	}
}

// 仓库清单本身也要守住：字段缺失或条目漏掉会让发布 job 在下载后才失败。
func TestRepositoryManifestIsComplete(t *testing.T) {
	m, err := loadManifest(filepath.Join("..", "..", "scripts", "runtimes", "manifest.yaml"))
	if err != nil {
		t.Fatalf("读取仓库清单: %v", err)
	}
	if m.Schema != 1 {
		t.Fatalf("schema=%d", m.Schema)
	}
	entries := append(append([]manifestEntry{}, m.Runtimes...), m.Components...)
	if len(entries) == 0 {
		t.Fatal("清单为空")
	}
	kinds := map[string]bool{}
	for _, e := range entries {
		name := displayName(e)
		if e.Kind == "" || e.Version == "" || e.Source == "" || e.File == "" || e.Entry == "" {
			t.Errorf("%s: 字段不完整: %+v", name, e)
		}
		if !strings.HasSuffix(strings.ToLower(e.File), ".zip") {
			t.Errorf("%s: file 必须是 zip（客户端只认 zip）: %s", name, e.File)
		}
		if strings.Contains(e.File, "..") {
			t.Errorf("%s: file 含越界路径: %s", name, e.File)
		}
		kinds[e.Kind] = true
	}
	for _, want := range []string{"python", "node", "jdk", "go", "dotnet", "uv"} {
		if !kinds[want] {
			t.Errorf("清单缺少运行时 %q", want)
		}
	}
}
