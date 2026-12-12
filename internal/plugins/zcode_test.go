package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZcodeConstants(t *testing.T) {
	if ZcodeBundledRootEnv != "CHIRON_ZCODE_PLUGINS_PATH" {
		t.Fatalf("环境变量名不对：%q", ZcodeBundledRootEnv)
	}
	if ZcodeSchemaVersion != 1 {
		t.Fatalf("版本不对：%d", ZcodeSchemaVersion)
	}
	if ZcodeLicenseOK != "ok" || ZcodeLicenseBlocked != "blocked" {
		t.Fatalf("许可常量不对：%q/%q", ZcodeLicenseOK, ZcodeLicenseBlocked)
	}
	if ZcodeCommandMaxNameChars != 64 {
		t.Fatalf("名字上限不对：%d", ZcodeCommandMaxNameChars)
	}
	if ZcodeNameSeparator != ":" {
		t.Fatalf("分隔符不对：%q", ZcodeNameSeparator)
	}
}

// ---------- 命令名 ----------

// **只允许小写字母数字下划线冒号连字符**。
func TestZcodeCommandNamePattern(t *testing.T) {
	for _, valid := range []string{"deploy", "a1", "deploy:k8s", "my_cmd", "a-b", "a:b:c"} {
		if !ZcodeCommandNamePattern.MatchString(valid) {
			t.Errorf("%q 应合法", valid)
		}
	}
	for _, invalid := range []string{"", "-a", ":a", "A", "中文", "a b", "a.b", "_a"} {
		if ZcodeCommandNamePattern.MatchString(invalid) {
			t.Errorf("%q 应非法", invalid)
		}
	}
	// 长度上限 64
	if ZcodeCommandNamePattern.MatchString(strings.Repeat("a", 65)) {
		t.Fatal("65 字符应非法")
	}
	if !ZcodeCommandNamePattern.MatchString(strings.Repeat("a", 64)) {
		t.Fatal("64 字符应合法")
	}
}

// ---------- 树哈希 ----------

// **换行归一只对文本文件做**。
func TestZcodeTreeHashLineEndingNormalization(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	// 文本文件：CRLF 与 LF 应同哈希
	_ = os.WriteFile(filepath.Join(first, "a.md"), []byte("line1\r\nline2\r\n"), 0o644)
	_ = os.WriteFile(filepath.Join(second, "a.md"), []byte("line1\nline2\n"), 0o644)

	firstHash, err := ZcodeTreeHash(first)
	if err != nil {
		t.Fatalf("计算失败：%v", err)
	}
	secondHash, _ := ZcodeTreeHash(second)

	if firstHash != secondHash {
		t.Fatalf("文本换行不该影响哈希：\n%s\n%s", firstHash, secondHash)
	}

	// **二进制文件：CRLF 不归一**
	binFirst := t.TempDir()
	binSecond := t.TempDir()
	_ = os.WriteFile(filepath.Join(binFirst, "a.bin"), []byte{'a', 0, '\r', '\n'}, 0o644)
	_ = os.WriteFile(filepath.Join(binSecond, "a.bin"), []byte{'a', 0, '\n'}, 0o644)

	binFirstHash, _ := ZcodeTreeHash(binFirst)
	binSecondHash, _ := ZcodeTreeHash(binSecond)

	if binFirstHash == binSecondHash {
		t.Fatal("二进制换行应影响哈希")
	}
}

// **内容边界用 \0 分隔**。
func TestZcodeTreeHashBoundarySeparator(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	// 两个文件的内容拼接起来相同，但切分不同
	_ = os.WriteFile(filepath.Join(first, "a"), []byte("ab"), 0o644)
	_ = os.WriteFile(filepath.Join(first, "b"), []byte("c"), 0o644)

	_ = os.WriteFile(filepath.Join(second, "a"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(second, "b"), []byte("bc"), 0o644)

	firstHash, _ := ZcodeTreeHash(first)
	secondHash, _ := ZcodeTreeHash(second)

	if firstHash == secondHash {
		t.Fatal("切分不同应产生不同哈希")
	}
}

// 文件名参与哈希。
func TestZcodeTreeHashIncludesNames(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	_ = os.WriteFile(filepath.Join(first, "a.md"), []byte("same"), 0o644)
	_ = os.WriteFile(filepath.Join(second, "b.md"), []byte("same"), 0o644)

	firstHash, _ := ZcodeTreeHash(first)
	secondHash, _ := ZcodeTreeHash(second)

	if firstHash == secondHash {
		t.Fatal("文件名应参与哈希")
	}
}

// 空目录。
func TestZcodeTreeHashEmpty(t *testing.T) {
	hash, err := ZcodeTreeHash(t.TempDir())

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// 空哈希是 sha256 的空输入值
	if len(hash) != 64 {
		t.Fatalf("应是 64 位十六进制：%d", len(hash))
	}
}

// 确定性：重复计算同值。
func TestZcodeTreeHashDeterministic(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.md"), []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "sub", "b.md"), []byte("y"), 0o644)

	first, _ := ZcodeTreeHash(dir)
	second, _ := ZcodeTreeHash(dir)

	if first != second {
		t.Fatal("应确定")
	}
}

// ---------- 路径安全 ----------

func TestZcodeSafePackageDir(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg-a"), 0o755)

	// 正常
	if got := ZcodeSafePackageDir(root, "pkg-a"); got == "" {
		t.Fatal("应解析成功")
	}

	// **绝对路径拒绝**
	if got := ZcodeSafePackageDir(root, "/etc"); got != "" {
		t.Fatalf("绝对路径应拒绝：%q", got)
	}
	if got := ZcodeSafePackageDir(root, root); got != "" {
		t.Fatalf("绝对路径应拒绝：%q", got)
	}

	// **`..` 拒绝**
	if got := ZcodeSafePackageDir(root, "../outside"); got != "" {
		t.Fatalf("上跳应拒绝：%q", got)
	}
	if got := ZcodeSafePackageDir(root, "a/../../b"); got != "" {
		t.Fatalf("路径段含 .. 应拒绝：%q", got)
	}

	// **必须是目录**
	_ = os.WriteFile(filepath.Join(root, "afile"), []byte("x"), 0o644)
	if got := ZcodeSafePackageDir(root, "afile"); got != "" {
		t.Fatalf("文件应拒绝：%q", got)
	}

	// 不存在
	if got := ZcodeSafePackageDir(root, "missing"); got != "" {
		t.Fatalf("不存在应拒绝：%q", got)
	}

	// 空
	if got := ZcodeSafePackageDir(root, ""); got != "" {
		t.Fatalf("空应拒绝：%q", got)
	}
}

// ---------- 清单解析 ----------

// **四种拒绝**。
func TestParseZcodePackageRejections(t *testing.T) {
	root := t.TempDir()

	// 不是对象
	if got := ParseZcodePackage("not an object", root, ZcodeVerifyOptions{}); got != nil {
		t.Fatal("应拒绝")
	}

	// 缺必需字段
	for _, missing := range []string{"name", "version", "license", "license_status"} {
		entry := map[string]any{
			"name": "p", "version": "1", "license": "MIT", "license_status": "ok",
		}
		delete(entry, missing)
		if got := ParseZcodePackage(entry, root, ZcodeVerifyOptions{}); got != nil {
			t.Errorf("缺 %s 应拒绝", missing)
		}
	}

	// **许可状态非法**
	entry := map[string]any{
		"name": "p", "version": "1", "license": "MIT", "license_status": "unknown",
	}
	if got := ParseZcodePackage(entry, root, ZcodeVerifyOptions{}); got != nil {
		t.Fatal("非法状态应拒绝")
	}
}

func TestParseZcodePackageValid(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg"), 0o755)

	entry := map[string]any{
		"name":           "my-plugin",
		"version":        "1.2.3",
		"license":        "MIT",
		"license_status": "ok",
		"path":           "pkg",
		"skills":         "skills/",
		"commands":       "commands/",
		"mcp":            map[string]any{"server": "x"},
		"ui":             map[string]any{"icon": "star"},
		"sha256":         "abc123",
		"tier":           "full",
	}

	pkg := ParseZcodePackage(entry, root, ZcodeVerifyOptions{Verify: false})

	if pkg == nil {
		t.Fatal("应解析成功")
	}
	if pkg.Name != "my-plugin" || pkg.Version != "1.2.3" {
		t.Fatalf("字段不对：%+v", pkg)
	}
	if pkg.Tier != "full" {
		t.Fatalf("tier 不对：%q", pkg.Tier)
	}
	if pkg.Skills != "skills/" {
		t.Fatalf("skills 不对：%q", pkg.Skills)
	}
	if pkg.MCP == nil || pkg.UI == nil {
		t.Fatal("嵌套对象应保留")
	}
	if !pkg.Loadable() {
		t.Fatal("应可加载")
	}
}

// **tier 默认 skill**。
func TestParseZcodePackageDefaultTier(t *testing.T) {
	pkg := ParseZcodePackage(map[string]any{
		"name": "p", "version": "1", "license": "MIT", "license_status": "ok",
	}, t.TempDir(), ZcodeVerifyOptions{})

	if pkg.Tier != ZcodeDefaultTier {
		t.Fatalf("应用默认：%q", pkg.Tier)
	}
}

// **各字段的空值处理**。
func TestParseZcodePackageEmptyFields(t *testing.T) {
	pkg := ParseZcodePackage(map[string]any{
		"name": "p", "version": "1", "license": "MIT", "license_status": "ok",
		"skills": "", "commands": "", "mcp": "not-an-object", "ui": []any{},
	}, t.TempDir(), ZcodeVerifyOptions{})

	// **空串与错类型都归成零值**
	if pkg.Skills != "" || pkg.Commands != "" {
		t.Fatalf("空串应归零：%+v", pkg)
	}
	if pkg.MCP != nil || pkg.UI != nil {
		t.Fatalf("非对象应归零：%+v", pkg)
	}
}

// **路径逃逸产生 load_error 但条目保留**。
func TestParseZcodePackagePathEscape(t *testing.T) {
	root := t.TempDir()

	pkg := ParseZcodePackage(map[string]any{
		"name": "evil", "version": "1", "license": "MIT", "license_status": "ok",
		"path": "../outside",
	}, root, ZcodeVerifyOptions{})

	// **条目保留**
	if pkg == nil {
		t.Fatal("条目应保留")
	}
	if pkg.LoadError == "" {
		t.Fatal("应记录错误")
	}
	if !strings.Contains(pkg.LoadError, "outside bundled root") {
		t.Fatalf("错误消息不对：%q", pkg.LoadError)
	}
	if pkg.Loadable() {
		t.Fatal("不该可加载")
	}
}

// **哈希不匹配产生 load_error**。
func TestParseZcodePackageHashMismatch(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "pkg", "a.md"), []byte("content"), 0o644)

	pkg := ParseZcodePackage(map[string]any{
		"name": "p", "version": "1", "license": "MIT", "license_status": "ok",
		"path": "pkg", "sha256": "wrong-hash",
	}, root, ZcodeVerifyOptions{Verify: true})

	if pkg == nil {
		t.Fatal("条目应保留")
	}
	if !strings.Contains(pkg.LoadError, "sha256 mismatch") {
		t.Fatalf("应报不匹配：%q", pkg.LoadError)
	}
	// 带期望值与实际值
	if !strings.Contains(pkg.LoadError, "wrong-hash") {
		t.Fatalf("应含期望值：%q", pkg.LoadError)
	}
	if pkg.Loadable() {
		t.Fatal("不该可加载")
	}
}

// 哈希匹配。
func TestParseZcodePackageHashMatch(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "pkg", "a.md"), []byte("content"), 0o644)

	correct, _ := ZcodeTreeHash(filepath.Join(root, "pkg"))

	pkg := ParseZcodePackage(map[string]any{
		"name": "p", "version": "1", "license": "MIT", "license_status": "ok",
		"path": "pkg", "sha256": correct,
	}, root, ZcodeVerifyOptions{Verify: true})

	if pkg.LoadError != "" {
		t.Fatalf("不该有错误：%q", pkg.LoadError)
	}
	if !pkg.Loadable() {
		t.Fatal("应可加载")
	}
}

// **关闭校验时不比对哈希**。
func TestParseZcodePackageNoVerify(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg"), 0o755)

	pkg := ParseZcodePackage(map[string]any{
		"name": "p", "version": "1", "license": "MIT", "license_status": "ok",
		"path": "pkg", "sha256": "totally-wrong",
	}, root, ZcodeVerifyOptions{Verify: false})

	if pkg.LoadError != "" {
		t.Fatalf("不该校验：%q", pkg.LoadError)
	}
}

// ---------- loadable 三道与 ----------

func TestZcodePackageLoadable(t *testing.T) {
	// 全满足
	if !(ZcodePackage{LicenseStatus: ZcodeLicenseOK, Path: "/p"}).Loadable() {
		t.Fatal("应可加载")
	}
	// **许可被阻**
	if (ZcodePackage{LicenseStatus: ZcodeLicenseBlocked, Path: "/p"}).Loadable() {
		t.Fatal("许可被阻不该加载")
	}
	// **无路径**
	if (ZcodePackage{LicenseStatus: ZcodeLicenseOK}).Loadable() {
		t.Fatal("无路径不该加载")
	}
	// **有 load_error**（最容易漏的一条）
	if (ZcodePackage{LicenseStatus: ZcodeLicenseOK, Path: "/p",
		LoadError: "sha256 mismatch"}).Loadable() {
		t.Fatal("有错误不该加载")
	}
}

// ---------- 描述 ----------

// **mcp 与 ui 输出布尔而不是内容**。
func TestZcodePackageDescriptor(t *testing.T) {
	pkg := ZcodePackage{
		Name:          "p",
		Version:       "1",
		License:       "MIT",
		LicenseStatus: ZcodeLicenseOK,
		Tier:          "skill",
		Path:          "/p",
		Skills:        "skills/",
		MCP:           map[string]any{"server": "x"},
		UI:            map[string]any{"icon": "star"},
		SHA256:        "abc",
	}

	desc := pkg.Descriptor()

	if desc["mcp"] != true {
		t.Fatalf("mcp 应是布尔：%v", desc["mcp"])
	}
	if desc["ui"] != true {
		t.Fatalf("ui 应是布尔：%v", desc["ui"])
	}
	// **内容在 ui_meta 里**
	uiMeta, isMap := desc["ui_meta"].(map[string]any)
	if !isMap || uiMeta["icon"] != "star" {
		t.Fatalf("ui_meta 不对：%v", desc["ui_meta"])
	}
	// **空字段输出 nil**
	emptyDesc := ZcodePackage{}.Descriptor()
	if emptyDesc["skills"] != nil {
		t.Fatalf("空 skills 应是 nil：%v", emptyDesc["skills"])
	}
}

// ---------- 装载与缓存 ----------

func writeZcodeManifest(t *testing.T, root string, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, ZcodeManifestName),
		[]byte(content), 0o644); err != nil {
		t.Fatalf("写清单失败：%v", err)
	}
}

// **四种整体失败**。
func TestLoadZcodePackagesFailures(t *testing.T) {
	ResetZcodeCache()

	// 空根
	if got := LoadZcodePackages("", ZcodeVerifyOptions{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// 清单不存在
	if got := LoadZcodePackages(t.TempDir(), ZcodeVerifyOptions{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// 非法 JSON
	root := t.TempDir()
	writeZcodeManifest(t, root, "{bad")
	if got := LoadZcodePackages(root, ZcodeVerifyOptions{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// **版本不符**
	root = t.TempDir()
	writeZcodeManifest(t, root, `{"schema_version": 2, "plugins": []}`)
	if got := LoadZcodePackages(root, ZcodeVerifyOptions{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// 缺 plugins 数组
	root = t.TempDir()
	writeZcodeManifest(t, root, `{"schema_version": 1}`)
	if got := LoadZcodePackages(root, ZcodeVerifyOptions{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

func TestLoadZcodePackagesValid(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg-a"), 0o755)

	writeZcodeManifest(t, root, `{
		"schema_version": 1,
		"plugins": [
			{"name": "a", "version": "1", "license": "MIT", "license_status": "ok",
			 "path": "pkg-a"},
			{"name": "bad", "version": "1"},
			{"name": "b", "version": "2", "license": "Apache", "license_status": "blocked"}
		]
	}`)

	pkgs := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: false})

	// **坏条目被跳过，好的保留**
	if len(pkgs) != 2 {
		t.Fatalf("应有 2 个：%d", len(pkgs))
	}
	if pkgs[0].Name != "a" || pkgs[1].Name != "b" {
		t.Fatalf("内容不对：%v", pkgs)
	}
}

// **缓存键含 verify**。
func TestLoadZcodePackagesCacheKey(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg"), 0o755)
	writeZcodeManifest(t, root, `{
		"schema_version": 1,
		"plugins": [{"name":"p","version":"1","license":"MIT",
		             "license_status":"ok","path":"pkg","sha256":"wrong"}]
	}`)

	// 不校验 → 无错误
	noVerify := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: false})
	if len(noVerify) != 1 || noVerify[0].LoadError != "" {
		t.Fatalf("不校验不该有错：%+v", noVerify)
	}

	// **校验 → 有错误**（证明没有共用缓存）
	verified := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true})
	if len(verified) != 1 || verified[0].LoadError == "" {
		t.Fatalf("校验应有错：%+v", verified)
	}
}

// 缓存复用。
func TestLoadZcodePackagesCacheHit(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	writeZcodeManifest(t, root, `{"schema_version":1,"plugins":[]}`)

	first := LoadZcodePackages(root, ZcodeVerifyOptions{})
	second := LoadZcodePackages(root, ZcodeVerifyOptions{})

	if len(first) != 0 || len(second) != 0 {
		t.Fatal("都应是空")
	}
}

// ---------- 技能根 ----------

func TestEnabledZcodeSkillRoots(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "pkg", "skills"), 0o755)

	writeZcodeManifest(t, root, `{
		"schema_version":1,
		"plugins":[
			{"name":"a","version":"1","license":"MIT","license_status":"ok",
			 "path":"pkg","skills":"skills"},
			{"name":"b","version":"1","license":"MIT","license_status":"ok",
			 "path":"pkg","skills":"missing-dir"},
			{"name":"c","version":"1","license":"MIT","license_status":"blocked",
			 "path":"pkg","skills":"skills"}
		]
	}`)

	roots := EnabledZcodeSkillRoots(root)

	// **只 a 的目录存在且许可是 ok**
	if len(roots) != 1 {
		t.Fatalf("应有 1 个：%v", roots)
	}
	if !strings.HasSuffix(roots[0], "skills") {
		t.Fatalf("路径不对：%q", roots[0])
	}
}

// ---------- 命令文本解析 ----------

// **未闭合 frontmatter 要报错**。
func TestSplitFrontmatterUnclosed(t *testing.T) {
	_, err := SplitFrontmatter("---\nname: x\nno closing delim\n")

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "not closed") {
		t.Fatalf("消息不对：%v", err)
	}
}

// 无 frontmatter。
func TestSplitFrontmatterAbsent(t *testing.T) {
	result, err := SplitFrontmatter("just a body\nsecond line")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(result.Meta) != 0 {
		t.Fatalf("不该有 meta：%v", result.Meta)
	}
	if result.Body != "just a body\nsecond line" {
		t.Fatalf("正文不对：%q", result.Body)
	}
}

func TestSplitFrontmatterValid(t *testing.T) {
	text := "---\ndescription: \"带引号的说明\"\nargument-hint: [file]\nskills: a, b\n\n# comment\n  nested: skipped\nno-colon-line\n---\nline1\nline2\n"

	result, err := SplitFrontmatter(text)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if result.Meta["description"] != "带引号的说明" {
		t.Fatalf("引号应剥掉：%q", result.Meta["description"])
	}
	if result.Meta["argument-hint"] != "[file]" {
		t.Fatalf("hint 不对：%q", result.Meta["argument-hint"])
	}
	// **缩进行被跳过**
	if _, exists := result.Meta["nested"]; exists {
		t.Fatalf("缩进行不该记录：%v", result.Meta)
	}
	// **无冒号行被跳过**
	if result.Meta["no-colon-line"] != "" {
		t.Fatalf("无冒号行不该记录：%v", result.Meta)
	}
	// **正文前导换行被去掉**
	if result.Body != "line1\nline2\n" {
		t.Fatalf("正文不对：%q", result.Body)
	}
}

// key 转小写。
func TestSplitFrontmatterLowercaseKeys(t *testing.T) {
	result, _ := SplitFrontmatter("---\nDESCRIPTION: x\n---\nbody")

	if result.Meta["description"] != "x" {
		t.Fatalf("键应转小写：%v", result.Meta)
	}
}

// 换行归一。
func TestSplitFrontmatterNewlineNormalization(t *testing.T) {
	result, err := SplitFrontmatter("---\r\ndescription: x\r\n---\r\nbody\r\n")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if result.Meta["description"] != "x" {
		t.Fatalf("CRLF 应归一：%q", result.Meta["description"])
	}
}

// ---------- 引号 ----------

func TestStripQuotes(t *testing.T) {
	// 成对剥
	if got := StripQuotes(`"value"`); got != "value" {
		t.Fatalf("应剥：%q", got)
	}
	if got := StripQuotes(`'value'`); got != "value" {
		t.Fatalf("应剥：%q", got)
	}

	// **不成对不剥**
	if got := StripQuotes(`"value'`); got != `"value'` {
		t.Fatalf("不该剥：%q", got)
	}
	if got := StripQuotes(`"value`); got != `"value` {
		t.Fatalf("不该剥：%q", got)
	}
	// 太短
	if got := StripQuotes(`"`); got != `"` {
		t.Fatalf("不该剥：%q", got)
	}
}

// ---------- skills 解析 ----------

func TestParseSkillList(t *testing.T) {
	// 逗号分隔
	got := ParseSkillList("a, b , c")
	if len(got) != 3 || got[0] != "a" || got[2] != "c" {
		t.Fatalf("解析不对：%v", got)
	}

	// **数组形式**
	got = ParseSkillList("[a, b]")
	if len(got) != 2 || got[0] != "a" {
		t.Fatalf("数组形式不对：%v", got)
	}

	// **带引号**
	got = ParseSkillList(`"a", 'b'`)
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("应去引号：%v", got)
	}

	// 空
	if got := ParseSkillList(""); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	if got := ParseSkillList("  ,  ,  "); len(got) != 0 {
		t.Fatalf("应过滤空项：%v", got)
	}
}

// ---------- 命令解析 ----------

// **四道校验**。
func TestParseCommandTextRejections(t *testing.T) {
	// 1. 名字非法
	_, err := ParseCommandText("body", ZcodeCommandInput{Name: "INVALID"})
	if err == nil || !strings.Contains(err.Error(), "invalid command name") {
		t.Fatalf("应报名字：%v", err)
	}

	// 3. **既无描述又无正文**
	_, err = ParseCommandText("---\nargument-hint: x\n---\n   \n", ZcodeCommandInput{
		Name: "ok",
	})
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "neither a description") {
		t.Fatalf("消息不对：%v", err)
	}

	// 4. **内联 shell**
	_, err = ParseCommandText("run this !`ls`", ZcodeCommandInput{Name: "ok"})
	if err == nil {
		t.Fatal("应禁止内联 shell")
	}
	if !strings.Contains(err.Error(), "dynamic shell blocks") {
		t.Fatalf("消息不对：%v", err)
	}

	// 4'. **围栏 shell**
	_, err = ParseCommandText("line\n```!\nrm -rf /\n", ZcodeCommandInput{Name: "ok"})
	if err == nil {
		t.Fatal("应禁止围栏 shell")
	}
}

// 描述取正文首行的兜底。
func TestParseCommandTextDescriptionFallback(t *testing.T) {
	command, err := ParseCommandText("\n\n  部署到 k8s  \n\n更多内容", ZcodeCommandInput{
		Name: "deploy",
	})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **取第一个非空行的 stripped**
	if command.Description != "部署到 k8s" {
		t.Fatalf("描述不对：%q", command.Description)
	}
}

func TestParseCommandTextValid(t *testing.T) {
	text := "---\ndescription: 部署命令\nargument-hint: [env]\nskills: deploy, k8s\n---\n执行部署到 {env}"

	command, err := ParseCommandText(text, ZcodeCommandInput{
		Name:    "deploy:k8s",
		Plugin:  "my-plugin",
		Version: "1.0",
		Source:  "deploy/k8s.md",
	})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if command.Description != "部署命令" {
		t.Fatalf("描述不对：%q", command.Description)
	}
	if command.ArgumentHint != "[env]" {
		t.Fatalf("hint 不对：%q", command.ArgumentHint)
	}
	if len(command.Skills) != 2 {
		t.Fatalf("skills 不对：%v", command.Skills)
	}
	if command.Template != "执行部署到 {env}" {
		t.Fatalf("模板不对：%q", command.Template)
	}
	if command.Plugin != "my-plugin" || command.Version != "1.0" {
		t.Fatalf("元数据不对：%+v", command)
	}

	// 描述符
	desc := command.Descriptor()
	if desc["name"] != "deploy:k8s" {
		t.Fatalf("描述符不对：%v", desc)
	}
}

// ---------- 命令名推导 ----------

// **子目录变命名空间**。
func TestZcodeCommandNameFromPath(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "deploy"), 0o755)

	// 顶层
	name, err := ZcodeCommandNameFromPath(filepath.Join(root, "build.md"), root)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if name != "build" {
		t.Fatalf("名字不对：%q", name)
	}

	// **子目录 → 冒号**
	name, err = ZcodeCommandNameFromPath(filepath.Join(root, "deploy", "k8s.md"), root)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if name != "deploy:k8s" {
		t.Fatalf("名字不对：%q", name)
	}

	// 多层
	_ = os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	name, _ = ZcodeCommandNameFromPath(filepath.Join(root, "a", "b", "c.md"), root)
	if name != "a:b:c" {
		t.Fatalf("多层不对：%q", name)
	}

	// **非法名字报错**
	_, err = ZcodeCommandNameFromPath(filepath.Join(root, "BAD.md"), root)
	if err == nil {
		t.Fatal("大写应报错")
	}
}

// ---------- 命令装载 ----------

func TestZcodeCommandFiles(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "b.md"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "a.md"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "sub", "c.md"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "notmd.txt"), []byte("x"), 0o644)

	files := ZcodeCommandFiles(root)

	if len(files) != 3 {
		t.Fatalf("应有 3 个：%v", files)
	}
	// **按相对路径排序**
	if !strings.HasSuffix(files[0], "a.md") {
		t.Fatalf("应排序：%v", files)
	}
	if !strings.HasSuffix(files[1], "b.md") {
		t.Fatalf("应排序：%v", files)
	}
	if !strings.Contains(files[2], "c.md") {
		t.Fatalf("应排序：%v", files)
	}
}

func TestZcodeCommandsRoot(t *testing.T) {
	pkgDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pkgDir, "commands"), 0o755)

	// 正常
	root := ZcodeCommandsRoot(ZcodePackage{
		Name: "p", Path: pkgDir, Commands: "commands",
	})
	if root == "" {
		t.Fatal("应解析成功")
	}

	// **无 path 或 commands**
	if got := ZcodeCommandsRoot(ZcodePackage{Commands: "commands"}); got != "" {
		t.Fatalf("无 path 应空：%q", got)
	}
	if got := ZcodeCommandsRoot(ZcodePackage{Path: pkgDir}); got != "" {
		t.Fatalf("无 commands 应空：%q", got)
	}

	// **绝对路径拒绝**
	if got := ZcodeCommandsRoot(ZcodePackage{Path: pkgDir, Commands: "/etc"}); got != "" {
		t.Fatalf("绝对路径应拒绝：%q", got)
	}

	// **上跳拒绝**
	if got := ZcodeCommandsRoot(ZcodePackage{Path: pkgDir, Commands: "../x"}); got != "" {
		t.Fatalf("上跳应拒绝：%q", got)
	}

	// **目录不存在拒绝**
	if got := ZcodeCommandsRoot(ZcodePackage{Path: pkgDir, Commands: "missing"}); got != "" {
		t.Fatalf("不存在应拒绝：%q", got)
	}
}

// 装载的完整链路含容错与重名。
func TestLoadZcodeCommands(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg-a")
	_ = os.MkdirAll(filepath.Join(pkgDir, "commands"), 0o755)

	// 一条正常、一条名字非法、一条解析失败
	_ = os.WriteFile(filepath.Join(pkgDir, "commands", "good.md"),
		[]byte("---\ndescription: 好的命令\n---\n模板内容"), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "commands", "BAD.md"),
		[]byte("body"), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "commands", "hasshell.md"),
		[]byte("---\ndescription: x\n---\n!`ls`"), 0o644)

	writeZcodeManifest(t, root, `{
		"schema_version":1,
		"plugins":[{"name":"a","version":"1","license":"MIT",
		            "license_status":"ok","path":"pkg-a","commands":"commands"}]
	}`)

	commands := LoadZcodeCommands(root)

	// **只有 good 通过**
	if len(commands) != 1 {
		t.Fatalf("应有 1 条：%v", commands)
	}
	if commands[0].Name != "good" {
		t.Fatalf("名字不对：%q", commands[0].Name)
	}
	if commands[0].Plugin != "a" {
		t.Fatalf("插件名不对：%q", commands[0].Plugin)
	}
	if commands[0].Source != "good.md" {
		t.Fatalf("来源不对：%q", commands[0].Source)
	}
}

// **重名保留先加载的**。
func TestLoadZcodeCommandsDuplicate(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()

	// 两个包各有一条同名命令
	for _, pkgName := range []string{"pkg-a", "pkg-b"} {
		dir := filepath.Join(root, pkgName, "commands")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "same.md"),
			[]byte("---\ndescription: from "+pkgName+"\n---\nbody"), 0o644)
	}

	writeZcodeManifest(t, root, `{
		"schema_version":1,
		"plugins":[
			{"name":"a","version":"1","license":"MIT","license_status":"ok",
			 "path":"pkg-a","commands":"commands"},
			{"name":"b","version":"1","license":"MIT","license_status":"ok",
			 "path":"pkg-b","commands":"commands"}
		]
	}`)

	commands := LoadZcodeCommands(root)

	if len(commands) != 1 {
		t.Fatalf("应只 1 条（去重）：%v", commands)
	}
	// **先加载的（a）保留**
	if commands[0].Plugin != "a" {
		t.Fatalf("应保留先加载的：%q", commands[0].Plugin)
	}
}

// **不可加载的包被跳过**。
func TestLoadZcodeCommandsSkipsUnloadable(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg")
	_ = os.MkdirAll(filepath.Join(pkgDir, "commands"), 0o755)
	_ = os.WriteFile(filepath.Join(pkgDir, "commands", "cmd.md"),
		[]byte("---\ndescription: x\n---\ny"), 0o644)

	writeZcodeManifest(t, root, `{
		"schema_version":1,
		"plugins":[{"name":"a","version":"1","license":"MIT",
		            "license_status":"blocked","path":"pkg","commands":"commands"}]
	}`)

	if got := LoadZcodeCommands(root); len(got) != 0 {
		t.Fatalf("许可被阻不该加载：%v", got)
	}
}

// ---------- 描述 ----------

func TestDescribeZcodePackages(t *testing.T) {
	pkgs := []ZcodePackage{
		{Name: "a", LicenseStatus: ZcodeLicenseOK, Path: "/p"},
		{Name: "b", LicenseStatus: ZcodeLicenseBlocked, Path: "/p"},
	}

	desc := DescribeZcodePackages(pkgs)

	if !strings.Contains(desc, "2 total") {
		t.Fatalf("应含总数：%q", desc)
	}
	if !strings.Contains(desc, "1 loadable") {
		t.Fatalf("应含可加载数：%q", desc)
	}
}

// ---------- 端到端 ----------

// 清单 → 包 → 命令 → 描述的完整链路。
func TestZcodeEndToEnd(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "my-plugin")
	_ = os.MkdirAll(filepath.Join(pkgDir, "skills", "deploy"), 0o755)
	_ = os.MkdirAll(filepath.Join(pkgDir, "commands", "deploy"), 0o755)

	_ = os.WriteFile(filepath.Join(pkgDir, "skills", "deploy", "SKILL.md"),
		[]byte("# deploy skill"), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "commands", "deploy", "k8s.md"),
		[]byte("---\ndescription: 部署到 k8s\nargument-hint: [env]\nskills: deploy\n---\n执行部署"), 0o644)

	treeHash, err := ZcodeTreeHash(pkgDir)
	if err != nil {
		t.Fatalf("算哈希失败：%v", err)
	}

	manifest := map[string]any{
		"schema_version": 1,
		"plugins": []any{map[string]any{
			"name":           "my-plugin",
			"version":        "1.0.0",
			"license":        "MIT",
			"license_status": "ok",
			"path":           "my-plugin",
			"skills":         "skills",
			"commands":       "commands",
			"sha256":         treeHash,
			"tier":           "full",
		}},
	}
	encoded, _ := json.Marshal(manifest)
	writeZcodeManifest(t, root, string(encoded))

	// 1. 包可加载
	pkgs := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true})
	if len(pkgs) != 1 {
		t.Fatalf("应有 1 个：%v", pkgs)
	}
	if !pkgs[0].Loadable() {
		t.Fatalf("应可加载：%+v", pkgs[0])
	}

	// 2. 技能根
	roots := EnabledZcodeSkillRoots(root)
	if len(roots) != 1 {
		t.Fatalf("应有 1 个技能根：%v", roots)
	}

	// 3. 命令（名字含命名空间）
	commands := LoadZcodeCommands(root)
	if len(commands) != 1 {
		t.Fatalf("应有 1 条命令：%v", commands)
	}
	command := commands[0]
	if command.Name != "deploy:k8s" {
		t.Fatalf("名字应是命名空间形式：%q", command.Name)
	}
	if command.Description != "部署到 k8s" {
		t.Fatalf("描述不对：%q", command.Description)
	}
	if len(command.Skills) != 1 || command.Skills[0] != "deploy" {
		t.Fatalf("skills 不对：%v", command.Skills)
	}

	// 4. 描述符
	descriptors := ZcodePackageDescriptors(root)
	if len(descriptors) != 1 {
		t.Fatalf("应有 1 个描述符：%v", descriptors)
	}
	if descriptors[0]["loadable"] != true {
		t.Fatalf("描述符应标可加载：%v", descriptors[0])
	}
	commandDescriptors := ZcodeCommandDescriptors(root)
	if len(commandDescriptors) != 1 {
		t.Fatalf("应有 1 个命令描述符：%v", commandDescriptors)
	}
	if commandDescriptors[0]["name"] != "deploy:k8s" {
		t.Fatalf("命令描述符不对：%v", commandDescriptors[0])
	}
}

// 篡改检测：内容变了哈希就对不上。
func TestZcodeIntegrityEndToEnd(t *testing.T) {
	ResetZcodeCache()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg")
	_ = os.MkdirAll(pkgDir, 0o755)
	_ = os.WriteFile(filepath.Join(pkgDir, "a.md"), []byte("original"), 0o644)

	originalHash, _ := ZcodeTreeHash(pkgDir)

	manifest := map[string]any{
		"schema_version": 1,
		"plugins": []any{map[string]any{
			"name": "p", "version": "1", "license": "MIT", "license_status": "ok",
			"path": "pkg", "sha256": originalHash,
		}},
	}
	encoded, _ := json.Marshal(manifest)
	writeZcodeManifest(t, root, string(encoded))

	// 1. 未篡改时通过
	pkgs := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true})
	if !pkgs[0].Loadable() {
		t.Fatalf("应可加载：%+v", pkgs[0])
	}

	// 2. **篡改内容**
	_ = os.WriteFile(filepath.Join(pkgDir, "a.md"), []byte("tampered"), 0o644)
	ResetZcodeCache()

	pkgs = LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true})
	if pkgs[0].Loadable() {
		t.Fatal("篡改后不该可加载")
	}
	if !strings.Contains(pkgs[0].LoadError, "sha256 mismatch") {
		t.Fatalf("应报不匹配：%q", pkgs[0].LoadError)
	}

	// 3. **实体仍出现在列表里**（让用户看到问题）
	if len(pkgs) != 1 {
		t.Fatalf("条目应保留：%v", pkgs)
	}
}
