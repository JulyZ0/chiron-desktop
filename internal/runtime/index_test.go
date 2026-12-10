package runtime

import (
	"path/filepath"
	"testing"
)

func TestIndexRoundTrip(t *testing.T) {
	layout := NewLayout(t.TempDir())
	// 首次读取：不存在要返回空索引而不是报错
	empty, err := ReadIndex(layout)
	if err != nil {
		t.Fatalf("不存在不该报错：%v", err)
	}
	if len(empty.Entries) != 0 {
		t.Fatalf("应当是空索引：%+v", empty.Entries)
	}

	index := NewIndex(nil)
	index.Upsert(IndexEntry{
		Kind: KindPython, Version: "3.12.9", Platform: "windows-x86_64",
		SHA256: "abc", SizeBytes: 100, Dir: "runtimes/python/3.12.9",
		EntryPath: "runtimes/python/3.12.9/python.exe",
	})
	index.Upsert(IndexEntry{
		Kind: KindJDK, Version: "21.0.5+11", Dir: "runtimes/jdk/21.0.5_11",
	})
	if err := WriteIndex(layout, index); err != nil {
		t.Fatalf("写索引失败：%v", err)
	}
	if _, err := ReadIndex(layout); err != nil {
		t.Fatalf("读索引失败：%v", err)
	}

	read, _ := ReadIndex(layout)
	if len(read.Entries) != 2 {
		t.Fatalf("应当有 2 条：%+v", read.Entries)
	}
	// 排序：jdk 在 python 之前（按 kind 字典序）
	if read.Entries[0].Kind != KindJDK {
		t.Fatalf("排序不对：%+v", read.Entries)
	}

	available := read.AvailableByKind()
	if len(available[KindPython]) != 1 || available[KindPython][0] != "3.12.9" {
		t.Fatalf("可用版本不对：%+v", available)
	}
}

func TestIndexUpsertIsIdempotentByKey(t *testing.T) {
	index := NewIndex(nil)
	index.Upsert(IndexEntry{Kind: KindNode, Version: "22.11.0", Platform: "windows-x86_64", SHA256: "old"})
	index.Upsert(IndexEntry{Kind: KindNode, Version: "22.11.0", Platform: "windows-x86_64", SHA256: "new"})
	if len(index.Entries) != 1 {
		t.Fatalf("同 key 应当覆盖而不是追加：%+v", index.Entries)
	}
	if index.Entries[0].SHA256 != "new" {
		t.Fatal("应当被覆盖")
	}
	if index.Entries[0].InstalledAt == "" {
		t.Fatal("应当自动填 installed_at")
	}
}

func TestIndexRemove(t *testing.T) {
	index := NewIndex(nil)
	index.Upsert(IndexEntry{Kind: KindPython, Version: "3.12.9", Platform: "windows-x86_64"})
	index.Upsert(IndexEntry{Kind: KindPython, Version: "3.13.0", Platform: "windows-x86_64"})

	if !index.Remove(KindPython, "3.12.9", "windows-x86_64") {
		t.Fatal("应当删到")
	}
	if len(index.Entries) != 1 || index.Entries[0].Version != "3.13.0" {
		t.Fatalf("删错了：%+v", index.Entries)
	}
	if index.Remove(KindPython, "9.9.9", "") {
		t.Fatal("不存在不该返回 true")
	}
	// platform 传空表示"任意平台"
	if !index.Remove(KindPython, "3.13.0", "") {
		t.Fatal("空 platform 应当匹配")
	}
}

func TestParseIndexRejectsBadSchema(t *testing.T) {
	if _, err := ParseIndex([]byte(`{"schema":9,"entries":[]}`)); err == nil {
		t.Fatal("schema 不符应当报错")
	}
	if _, err := ParseIndex([]byte(`nope`)); err == nil {
		t.Fatal("非法 JSON 应当报错")
	}
}

func TestRelativeToPrefix(t *testing.T) {
	prefix := filepath.Join("C:", "data", "local")
	target := filepath.Join(prefix, "runtimes", "python", "3.12.9")
	if got := RelativeToPrefix(prefix, target); got != filepath.FromSlash("runtimes/python/3.12.9") {
		t.Fatalf("相对路径不对：%q", got)
	}
	// 不同盘/无法求相对时原样返回（不 panic、不编造）
	outside := filepath.Join("D:", "elsewhere")
	if got := RelativeToPrefix(prefix, outside); got == "" {
		t.Fatal("应当返回非空（最差是原路径）")
	}
}
