package knowledge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------- 键校验 ----------

func TestValidateKeyAccepts(t *testing.T) {
	valid := []string{
		"tenant/kb/doc/file.pdf",
		"a",
		"a/b/c",
		"file.PDF",
		"with_underscore-and.dash.txt",
		strings.Repeat("a", 512),
	}
	for _, key := range valid {
		if _, err := ValidateKey(key); err != nil {
			t.Errorf("%q 应合法：%v", key, err)
		}
	}
}

// 三条规则：不以 / 开头、不含 ../、字符集与长度。
func TestValidateKeyRejects(t *testing.T) {
	cases := []struct {
		key    string
		reason string
	}{
		{"", "为空"},
		{strings.Repeat("a", 513), "超过"},
		{"/absolute", "不能以 / 开头"},
		{"../escape", "穿越"},
		{"a/../../etc", "穿越"},
		{"a/..", "穿越"}, // 末尾的 .. 容易被整串搜索漏掉
		{"a/b/../c", "穿越"},
		{"has space", "非法字符"},
		{"has:colon", "非法字符"},
		{"中文", "非法字符"},
		{"back\\slash", "非法字符"},
	}
	for _, c := range cases {
		_, err := ValidateKey(c.key)
		if err == nil {
			t.Errorf("%q 应被拒", c.key)
			continue
		}
		if !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%q 的原因应含 %q，实际 %q", c.key, c.reason, err.Error())
		}
	}
}

// `a/..` 这种末尾穿越：整串搜 "../" 会漏掉。
func TestValidateKeyTrailingDotDot(t *testing.T) {
	if _, err := ValidateKey("tenant/.."); err == nil {
		t.Fatal("末尾的 .. 段应被拒")
	}
	// 但文件名里的双点不是穿越
	if _, err := ValidateKey("a/b..c"); err != nil {
		t.Fatalf("文件名里的双点不该被拒：%v", err)
	}
}

// ---------- 文件名清洗 ----------

func TestSafeFilename(t *testing.T) {
	cases := map[string]string{
		"file.pdf":    "file.pdf",
		"my file.pdf": "my_file.pdf",
		"a/b/c.pdf":   "a_b_c.pdf",   // 路径分隔符要被替换
		"../evil.pdf": "evil.pdf",    // 首尾的 . 被 trim
		"café.pdf":    "caf_.pdf",    // 非 ASCII 被替换
		"":            "file",        // 空用占位名
		"...":         "file",        // 全是点，trim 后为空
		"___":         "file",        // 全是下划线
		"file(1).pdf": "file_1_.pdf", // 括号
		"a  b.pdf":    "a_b.pdf",     // 连续不安全字符合并
	}
	for input, want := range cases {
		if got := SafeFilename(input); got != want {
			t.Errorf("SafeFilename(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestSafeFilenameLengthCap(t *testing.T) {
	long := strings.Repeat("a", 300) + ".pdf"
	got := SafeFilename(long)
	if len(got) > maxSafeNameLength {
		t.Fatalf("应截到 %d 字节，实际 %d", maxSafeNameLength, len(got))
	}
}

// ---------- 键构造 ----------

func TestBuildKey(t *testing.T) {
	key := BuildKey(42, "kb-1", "doc-2", "report.pdf")
	want := "42/kb-1/doc-2/report.pdf"
	if key != want {
		t.Fatalf("键不对：%q 期望 %q", key, want)
	}

	// 各部分都要清洗。注意 `..` 留在文件名里是无害的——
	// 它前后是 `_` 不是 `/`，构不成路径段（ValidateKey 按段检查）
	key = BuildKey(1, "kb/../x", "doc", "a b.pdf")
	if !strings.Contains(key, "kb_") {
		t.Fatalf("斜杠应被替换：%q", key)
	}
	if _, err := ValidateKey(key); err != nil {
		t.Fatalf("构造出的键应合法：%v（%q）", err, key)
	}
}

// ---------- 本地存储 ----------

func TestLocalBlobStoreRoundTrip(t *testing.T) {
	root := t.TempDir()
	store, err := NewLocalBlobStore(root)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	key := "1/kb/doc/file.txt"
	data := []byte("hello world")

	if store.Exists(key) {
		t.Fatal("写入前不该存在")
	}

	if err := store.Put(key, data, "text/plain"); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	if !store.Exists(key) {
		t.Fatal("写入后应存在")
	}

	got, err := store.Get(key)
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("内容不对：%q", got)
	}

	if err := store.Delete(key); err != nil {
		t.Fatalf("删除失败：%v", err)
	}
	if store.Exists(key) {
		t.Fatal("删除后不该存在")
	}
}

// 读不存在的文件返回 BlobMissing 而不是通用错误。
func TestLocalBlobStoreMissing(t *testing.T) {
	store, _ := NewLocalBlobStore(t.TempDir())

	_, err := store.Get("a/b/c.txt")
	if err == nil {
		t.Fatal("应报错")
	}
	if !errorsIs(err, ErrBlobMissing) {
		t.Fatalf("应是 BlobMissing：%v", err)
	}
}

// 删除不存在的文件不算错误。
func TestLocalBlobStoreDeleteMissing(t *testing.T) {
	store, _ := NewLocalBlobStore(t.TempDir())
	if err := store.Delete("a/b/c.txt"); err != nil {
		t.Fatalf("删除不存在的文件不该报错：%v", err)
	}
}

// 键逃逸要被双重拦下。
func TestLocalBlobStoreRejectsEscape(t *testing.T) {
	root := t.TempDir()
	store, _ := NewLocalBlobStore(root)

	cases := []string{
		"../outside.txt",
		"/absolute.txt",
		"a/../../outside.txt",
		"a/..",
	}
	for _, key := range cases {
		if err := store.Put(key, []byte("x"), ""); err == nil {
			t.Errorf("%q 应被拒", key)
		}
		if _, err := store.Get(key); err == nil {
			t.Errorf("%q 读取应被拒", key)
		}
		if store.Exists(key) {
			t.Errorf("%q 不该判为存在", key)
		}
	}
}

// 写入是原子的：先写临时文件再 rename。
func TestLocalBlobStoreAtomicWrite(t *testing.T) {
	root := t.TempDir()
	store, _ := NewLocalBlobStore(root)

	key := "a/b/file.txt"
	if err := store.Put(key, []byte("data"), ""); err != nil {
		t.Fatalf("写入失败：%v", err)
	}

	// 不该留下临时文件
	path := filepath.Join(root, "a", "b", "file.txt")
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("不该留下临时文件")
	}
}

func TestLocalBlobStoreOverwrite(t *testing.T) {
	store, _ := NewLocalBlobStore(t.TempDir())
	key := "a/file.txt"

	_ = store.Put(key, []byte("first"), "")
	_ = store.Put(key, []byte("second"), "")

	got, _ := store.Get(key)
	if string(got) != "second" {
		t.Fatalf("应被覆盖，实际 %q", got)
	}
}

func TestLocalBlobStoreCreatesRoot(t *testing.T) {
	parent := t.TempDir()
	nested := filepath.Join(parent, "deep", "nested", "root")

	store, err := NewLocalBlobStore(nested)
	if err != nil {
		t.Fatalf("应自动创建目录：%v", err)
	}
	if err := store.Put("a/b.txt", []byte("x"), ""); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
}

// errorsIs 是 errors.Is 的本地包装。
func errorsIs(err, target error) bool {
	for err != nil {
		if err == target {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		wrapped, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = wrapped.Unwrap()
	}
	return false
}
