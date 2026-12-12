package isolation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShadowManifestConstants(t *testing.T) {
	if ShadowManifestVersion != 1 {
		t.Fatalf("版本不对：%d", ShadowManifestVersion)
	}
	if ShadowHashChunkBytes != 1024*1024 {
		t.Fatalf("分块不对：%d", ShadowHashChunkBytes)
	}
	if ShadowRedactPlaceholder != "[redacted]" {
		t.Fatalf("占位不对：%q", ShadowRedactPlaceholder)
	}
	// **整个文件的脱敏说明带换行**
	if !strings.HasSuffix(ShadowRedactedFileNotice, "\n") {
		t.Fatalf("应带换行：%q", ShadowRedactedFileNotice)
	}
}

// ---------- .env 脱敏 ----------

// **保留前缀、替换值、保留换行**。
func TestRedactShadowBytesEnv(t *testing.T) {
	input := "APP_SECRET=super-secret\nDB_URL=postgres://x\n"
	output := string(RedactShadowBytes(".env", []byte(input)))

	// **键名保留**
	if !strings.Contains(output, "APP_SECRET=") {
		t.Fatalf("应保留键名：%q", output)
	}
	// **值不出现**
	if strings.Contains(output, "super-secret") {
		t.Fatalf("值不该出现：%q", output)
	}
	if strings.Contains(output, "postgres://x") {
		t.Fatalf("值不该出现：%q", output)
	}
	if !strings.Contains(output, "[redacted]") {
		t.Fatalf("应有占位：%q", output)
	}
}

// **空行与注释原样保留**。
func TestRedactShadowBytesEnvComments(t *testing.T) {
	input := "# 这是注释\n\nAPP_SECRET=x\n   # 缩进注释\n"
	output := string(RedactShadowBytes(".env", []byte(input)))

	if !strings.Contains(output, "# 这是注释") {
		t.Fatalf("注释应保留：%q", output)
	}
	if !strings.Contains(output, "   # 缩进注释") {
		t.Fatalf("缩进注释应保留：%q", output)
	}
	// **空行保留**
	if !strings.Contains(output, "\n\n") {
		t.Fatalf("空行应保留：%q", output)
	}
}

// **`export KEY=` 也识别**。
func TestRedactShadowBytesEnvExport(t *testing.T) {
	input := "export APP_SECRET=xxx\n"
	output := string(RedactShadowBytes(".env", []byte(input)))

	if !strings.Contains(output, "export APP_SECRET=") {
		t.Fatalf("应保留 export 前缀：%q", output)
	}
	if strings.Contains(output, "xxx") {
		t.Fatalf("值不该出现：%q", output)
	}
}

// **不命中 `KEY=` 的行整行替换**。
func TestRedactShadowBytesEnvOddLine(t *testing.T) {
	// 多行值的续行
	input := "APP_SECRET=first\n  continuation-with-secret\n"
	output := string(RedactShadowBytes(".env", []byte(input)))

	if strings.Contains(output, "continuation-with-secret") {
		t.Fatalf("续行不该保留：%q", output)
	}
}

// **`.env.` 前缀的变体都处理**。
func TestRedactShadowBytesEnvVariants(t *testing.T) {
	for _, name := range []string{
		".env.local", ".env.production", ".env.staging", ".env.anything",
		"config/.env.test", ".ENV",
	} {
		output := string(RedactShadowBytes(name, []byte("KEY=value\n")))
		if strings.Contains(output, "value") {
			t.Errorf("%q 的值不该出现：%q", name, output)
		}
	}
}

// **CRLF 换行要保留**。
func TestRedactShadowBytesCRLF(t *testing.T) {
	input := "A=1\r\nB=2\r\n"
	output := string(RedactShadowBytes(".env", []byte(input)))

	// **仍是 CRLF**
	if !strings.Contains(output, "\r\n") {
		t.Fatalf("应保留 CRLF：%q", output)
	}
	// **行数不变**
	if strings.Count(output, "\r\n") != 2 {
		t.Fatalf("应有 2 个 CRLF：%q", output)
	}
}

// **非法 UTF-8 → 整个文件替换**。
func TestRedactShadowBytesEnvInvalidUTF8(t *testing.T) {
	output := string(RedactShadowBytes(".env", []byte{'A', '=', 0xff, 0xfe}))

	if output != ShadowRedactedFileNotice {
		t.Fatalf("应整个替换：%q", output)
	}
}

// ---------- .npmrc / .netrc 脱敏 ----------

// **`.npmrc` 只抹密钥键**。
func TestRedactShadowBytesNpmrc(t *testing.T) {
	input := "registry=https://registry.npmjs.org/\n//registry.npmjs.org/:_authToken=secret-token\n"
	output := string(RedactShadowBytes(".npmrc", []byte(input)))

	// **普通配置保留**
	if !strings.Contains(output, "registry=https://registry.npmjs.org/") {
		t.Fatalf("普通配置应保留：%q", output)
	}
	// **密钥抹掉**
	if strings.Contains(output, "secret-token") {
		t.Fatalf("令牌不该出现：%q", output)
	}
	if !strings.Contains(output, "_authToken=") {
		t.Fatalf("键应保留：%q", output)
	}
}

// **npm 的三种凭证格式必须都被抹掉**。
//
// 这一组是对源实现缺陷的回归测试：源实现的正则键名字符集
// 是 `[A-Za-z0-9_.-]`，不允许 `/`，于是 `npm login` 写入的默认形式
// `//registry.npmjs.org/:_authToken=...` **完全匹配不到**。
//
// 而 `.npmrc` 在 `is_secret_path` 里被判为密钥路径，所以这不是「没开脱敏」
// 而是「开了脱敏却漏掉了最常见的那种格式」——token 会原样进入
// 影子工作树，而子 Agent 的 shell 能读到它。修正方式是给键名加上
// **可选的 `//host:path:` 前缀**。
func TestRedactShadowBytesNpmAuthTokenFormats(t *testing.T) {
	cases := []struct {
		name     string
		line     string
		mustHide []string
	}{
		{
			"标准 _authToken",
			"//registry.npmjs.org/:_authToken=npm_SECRET_TOKEN",
			[]string{"npm_SECRET_TOKEN"},
		},
		{
			"带端口与多层路径",
			"//nexus.local:8080/repository/npm/:_authToken=tok_special",
			[]string{"tok_special"},
		},
		{
			"_password",
			"//registry.npmjs.org/:_password=cGlyZWQtcGFzcw==",
			[]string{"cGlyZWQtcGFzcw=="},
		},
		{
			"@scope:_authToken",
			"@myscope:registry=https://r.example.com/",
			[]string{},
		},
		{
			"裸式 _authToken（源实现也能抹）",
			"_authToken=plain_token",
			[]string{"plain_token"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			output := string(RedactShadowBytes(".npmrc", []byte(testCase.line+"\n")))
			for _, secret := range testCase.mustHide {
				if strings.Contains(output, secret) {
					t.Fatalf("%q 不该出现：%q", secret, output)
				}
			}
		})
	}
}

// **普通配置不该被误伤**。
func TestRedactShadowBytesNpmrcPreservesOrdinary(t *testing.T) {
	for _, ordinary := range []string{
		"registry=https://registry.npmjs.org/",
		"strict-ssl=false",
		"email=me@example.com",
		"fund=false",
		"save-exact=true",
	} {
		output := string(RedactShadowBytes(".npmrc", []byte(ordinary+"\n")))
		if !strings.Contains(output, ordinary) {
			t.Errorf("普通配置不该被改：%q -> %q", ordinary, output)
		}
	}
}

// **`.netrc` 必须全抹非空非注释行**。
func TestRedactShadowBytesNetrc(t *testing.T) {
	// 典型的 netrc：没有 `=` 也没有 `:`
	input := "machine example.com\nlogin alice\npassword hunter2\n\nmachine other.org login bob password pass2\n"
	output := string(RedactShadowBytes(".netrc", []byte(input)))

	// **主机名、用户名、密码都不该出现**
	for _, secret := range []string{"example.com", "alice", "hunter2", "other.org", "bob", "pass2"} {
		if strings.Contains(output, secret) {
			t.Fatalf("%q 不该出现：%q", secret, output)
		}
	}
	// **注释与空行保留**
	if !strings.Contains(output, "\n\n") {
		t.Fatalf("空行应保留：%q", output)
	}
}

// `.netrc` 的注释保留。
func TestRedactShadowBytesNetrcComment(t *testing.T) {
	input := "# 我的凭证\nmachine x login y password z\n"
	output := string(RedactShadowBytes(".netrc", []byte(input)))

	if !strings.Contains(output, "# 我的凭证") {
		t.Fatalf("注释应保留：%q", output)
	}
}

// ---------- 其他密钥文件 ----------

// **不在已知类型的密钥文件整个替换**。
func TestRedactShadowBytesOtherSecrets(t *testing.T) {
	for _, name := range []string{
		"server.pem", "id_rsa", "private.key", "cert.p12", "secret.pfx",
		"deep/path/to/id_ed25519",
	} {
		output := string(RedactShadowBytes(name, []byte("-----BEGIN PRIVATE KEY-----\nMIIE...\n")))
		if output != ShadowRedactedFileNotice {
			t.Errorf("%q 应整个替换：%q", name, output)
		}
	}
}

// 普通文件名也走兜底（这个函数只被判定为密钥的路径调用）。
func TestRedactShadowBytesFallback(t *testing.T) {
	got := RedactShadowBytes("random.txt", []byte("content"))

	if string(got) != ShadowRedactedFileNotice {
		t.Fatalf("应兜底：%q", got)
	}
}

// ---------- 指纹匹配 ----------

// **mtime 为 0 时不匹配**。
func TestShadowFingerprintMatches(t *testing.T) {
	entry := ShadowFileEntry{Size: 100, MTIMENS: 1000}

	// 完全匹配
	if !ShadowFingerprintMatches(entry, 100, 1000) {
		t.Fatal("应匹配")
	}
	// **size 不同**
	if ShadowFingerprintMatches(entry, 101, 1000) {
		t.Fatal("size 不同不该匹配")
	}
	// **mtime 不同**
	if ShadowFingerprintMatches(entry, 100, 1001) {
		t.Fatal("mtime 不同不该匹配")
	}

	// **记录的 mtime 是 0 → 永远不匹配**
	unknown := ShadowFileEntry{Size: 100, MTIMENS: 0}
	if ShadowFingerprintMatches(unknown, 100, 1000) {
		t.Fatal("mtime 未知不该匹配")
	}
	if ShadowFingerprintMatches(unknown, 100, 0) {
		t.Fatal("两边都 0 也不该匹配")
	}
}

// **有哈希时优先比哈希**。
func TestShadowEntryMatchesTarget(t *testing.T) {
	// 有哈希：比哈希
	entry := ShadowFileEntry{SHA256: "abc123", Size: 100, MTIMENS: 1000}
	matches := ShadowEntryMatchesTarget(entry, 100, 1000, true, func() (string, error) {
		return "abc123", nil
	})
	if !matches {
		t.Fatal("哈希相同应匹配")
	}

	// **哈希不同 → 不匹配**（即使指纹一致）
	matches = ShadowEntryMatchesTarget(entry, 100, 1000, true, func() (string, error) {
		return "different", nil
	})
	if matches {
		t.Fatal("哈希不同不该匹配")
	}

	// **哈希计算失败 → 不匹配**
	matches = ShadowEntryMatchesTarget(entry, 100, 1000, true, func() (string, error) {
		return "", os.ErrNotExist
	})
	if matches {
		t.Fatal("计算失败不该匹配")
	}

	// **无哈希 → 退到指纹**
	noHash := ShadowFileEntry{Size: 100, MTIMENS: 1000}
	matches = ShadowEntryMatchesTarget(noHash, 100, 1000, true, nil)
	if !matches {
		t.Fatal("无哈希应比指纹")
	}

	// **不是普通文件 → 不匹配**
	if ShadowEntryMatchesTarget(noHash, 100, 1000, false, nil) {
		t.Fatal("非普通文件不该匹配")
	}
}

// **有哈希但没有 digest 函数 → 不匹配**（不是退回指纹）。
func TestShadowEntryMatchesTargetNoDigestFunc(t *testing.T) {
	entry := ShadowFileEntry{SHA256: "abc123", Size: 100, MTIMENS: 1000}

	matches := ShadowEntryMatchesTarget(entry, 100, 1000, true, nil)

	if matches {
		t.Fatal("无法验证哈希时不该判匹配")
	}
}

// ---------- 清单序列化 ----------

// **按键排序**。
func TestShadowManifestToJSON(t *testing.T) {
	manifest := NewShadowManifest()
	manifest.Files["z.txt"] = ShadowFileEntry{Size: 1}
	manifest.Files["a.txt"] = ShadowFileEntry{Size: 2}
	manifest.Files["m.txt"] = ShadowFileEntry{Size: 3}

	encoded, err := MarshalShadowManifest(manifest)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **顺序 a → m → z**
	text := string(encoded)
	indexA := strings.Index(text, "a.txt")
	indexM := strings.Index(text, "m.txt")
	indexZ := strings.Index(text, "z.txt")
	if indexA >= indexM || indexM >= indexZ {
		t.Fatalf("应排序：a=%d m=%d z=%d", indexA, indexM, indexZ)
	}
}

// 往返。
func TestShadowManifestRoundTrip(t *testing.T) {
	manifest := NewShadowManifest()
	manifest.Files["src/main.go"] = ShadowFileEntry{
		SHA256: "abc", Size: 100, Mode: 0o644, Tracked: true,
		Sensitive: false, MTIMENS: 1000,
	}
	manifest.Files[".env"] = ShadowFileEntry{
		SHA256: "def", Size: 20, Mode: 0o600, Tracked: false,
		Sensitive: true, MTIMENS: 2000,
	}

	encoded, _ := MarshalShadowManifest(manifest)
	var parsed any
	if err := json.Unmarshal(encoded, &parsed); err != nil {
		t.Fatalf("应合法 JSON：%v", err)
	}

	restored := ShadowManifestFromJSON(parsed)

	if len(restored.Files) != 2 {
		t.Fatalf("应有 2 条：%d", len(restored.Files))
	}
	main := restored.Files["src/main.go"]
	if main.SHA256 != "abc" || main.Size != 100 || !main.Tracked {
		t.Fatalf("字段不对：%+v", main)
	}
	if main.Mode != 0o644 {
		t.Fatalf("模式不对：%d", main.Mode)
	}
	env := restored.Files[".env"]
	if !env.Sensitive || env.Mode != 0o600 {
		t.Fatalf("敏感标记不对：%+v", env)
	}
	if restored.Version != ShadowManifestVersion {
		t.Fatalf("版本不对：%d", restored.Version)
	}
}

// **三处容错**。
func TestShadowManifestFromJSONFailures(t *testing.T) {
	// 顶层不是对象
	if got := ShadowManifestFromJSON("not an object"); len(got.Files) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	if got := ShadowManifestFromJSON(nil); len(got.Files) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// **单条坏掉跳过**
	raw := map[string]any{
		"version": 1,
		"files": map[string]any{
			"good.txt":  map[string]any{"sha256": "abc", "size": 10},
			"bad.txt":   "not an object",
			"worse.txt": map[string]any{"sha256": "x", "size": "not-a-number"},
		},
	}
	manifest := ShadowManifestFromJSON(raw)
	if len(manifest.Files) != 1 {
		t.Fatalf("应只保留 1 条：%v", manifest.Files)
	}
	if _, exists := manifest.Files["good.txt"]; !exists {
		t.Fatal("应保留好的那条")
	}
}

// 版本缺失用当前版本。
func TestShadowManifestFromJSONDefaultVersion(t *testing.T) {
	manifest := ShadowManifestFromJSON(map[string]any{})

	if manifest.Version != ShadowManifestVersion {
		t.Fatalf("应用默认版本：%d", manifest.Version)
	}
}

// ---------- 清单存取 ----------

func TestSaveAndLoadShadowManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "manifest.json")

	manifest := NewShadowManifest()
	manifest.Files["a.txt"] = ShadowFileEntry{SHA256: "abc", Size: 10}

	if err := SaveShadowManifest(path, manifest); err != nil {
		t.Fatalf("保存失败：%v", err)
	}

	// **无临时文件残留**
	if _, err := os.Stat(path + ShadowManifestTmpSuffix); err == nil {
		t.Fatal("不该残留临时文件")
	}

	loaded := LoadShadowManifest(path)
	if len(loaded.Files) != 1 {
		t.Fatalf("应有 1 条：%d", len(loaded.Files))
	}
	if loaded.Files["a.txt"].SHA256 != "abc" {
		t.Fatalf("内容不对：%+v", loaded.Files["a.txt"])
	}
}

// **读失败/非法 JSON → 空清单**。
func TestLoadShadowManifestFailures(t *testing.T) {
	dir := t.TempDir()

	// 不存在
	got := LoadShadowManifest(filepath.Join(dir, "missing.json"))
	if len(got.Files) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	if got.Version != ShadowManifestVersion {
		t.Fatalf("应是当前版本：%d", got.Version)
	}

	// 非法 JSON
	path := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(path, []byte("{not json"), 0o644)
	if got := LoadShadowManifest(path); len(got.Files) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 复制判定 ----------

// **两个条件都要满足**。
func TestShouldRedactShadowCopy(t *testing.T) {
	// 密钥 + 隔离策略 → 脱敏
	if !ShouldRedactShadowCopy(".env", CredentialPolicyIsolated) {
		t.Fatal("应脱敏")
	}
	if !ShouldRedactShadowCopy("id_rsa", CredentialPolicyIsolated) {
		t.Fatal("应脱敏")
	}

	// **密钥 + 标准策略 → 不脱敏**
	if ShouldRedactShadowCopy(".env", CredentialPolicyStandard) {
		t.Fatal("标准策略不该脱敏")
	}

	// **非密钥 + 隔离策略 → 不脱敏**
	if ShouldRedactShadowCopy("src/main.go", CredentialPolicyIsolated) {
		t.Fatal("非密钥不该脱敏")
	}
}

func TestHashShadowBytes(t *testing.T) {
	got := HashShadowBytes([]byte("content"))

	if len(got) != 64 {
		t.Fatalf("应是 64 位：%d", len(got))
	}
	if got != HashShadowBytes([]byte("content")) {
		t.Fatal("应确定")
	}
	if got == HashShadowBytes([]byte("other")) {
		t.Fatal("应不同")
	}
}

// ---------- 描述 ----------

func TestDescribeShadowManifest(t *testing.T) {
	if got := DescribeShadowManifest(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	manifest := NewShadowManifest()
	manifest.Files["a"] = ShadowFileEntry{Tracked: true, SHA256: "x"}
	manifest.Files["b"] = ShadowFileEntry{Sensitive: true}
	manifest.Files["c"] = ShadowFileEntry{}

	desc := DescribeShadowManifest(manifest)

	for _, expected := range []string{"3 file", "1 tracked", "1 sensitive", "1 hashed"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 脱敏 → 清单记录 → 序列化 → 读回的完整链路。
func TestShadowManifestEndToEnd(t *testing.T) {
	dir := t.TempDir()

	// 1. 三个文件：普通、.env、.pem
	files := map[string]string{
		"src/main.go": "package main\n",
		".env":        "APP_SECRET=must-not-leak\n",
		"server.pem":  "-----BEGIN-----\nprivate\n",
	}

	manifest := NewShadowManifest()
	for relative, content := range files {
		policy := CredentialPolicyStandard
		if IsSecretPath(relative) {
			policy = CredentialPolicyIsolated
		}

		data := []byte(content)
		if ShouldRedactShadowCopy(relative, policy) {
			data = RedactShadowBytes(relative, []byte(content))
		}

		manifest.Files[relative] = ShadowFileEntry{
			SHA256:    HashShadowBytes(data),
			Size:      int64(len(data)),
			Tracked:   false,
			Sensitive: IsSecretPath(relative),
		}
	}

	// 2. **密钥内容没有进清单**（清单里只有哈希与大小）
	encoded, _ := MarshalShadowManifest(manifest)
	text := string(encoded)
	if strings.Contains(text, "must-not-leak") {
		t.Fatal("清单里不该有密钥原文")
	}
	if strings.Contains(text, "private") {
		t.Fatal("清单里不该有私钥原文")
	}

	// 3. **敏感标记正确**
	if !manifest.Files[".env"].Sensitive {
		t.Fatal(".env 应标敏感")
	}
	if !manifest.Files["server.pem"].Sensitive {
		t.Fatal("pem 应标敏感")
	}
	if manifest.Files["src/main.go"].Sensitive {
		t.Fatal("普通文件不该标敏感")
	}

	// 4. 存盘与读回
	path := filepath.Join(dir, "manifest.json")
	if err := SaveShadowManifest(path, manifest); err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	loaded := LoadShadowManifest(path)
	if len(loaded.Files) != 3 {
		t.Fatalf("应有 3 条：%d", len(loaded.Files))
	}
	if loaded.Files[".env"].SHA256 != manifest.Files[".env"].SHA256 {
		t.Fatal("哈希往返不一致")
	}
}

// 脱敏的三个分支都产生「文件仍在、内容无害」的结果。
func TestShadowRedactBranchesEndToEnd(t *testing.T) {
	cases := []struct {
		name      string
		relative  string
		content   string
		secret    string
		preserved string
	}{
		{".env 保留键名", ".env", "KEY=secret-value\n", "secret-value", "KEY="},
		{".npmrc 保留普通行", ".npmrc",
			"registry=https://x/\n_authToken=tok\n", "tok", "registry=https://x/"},
		{"其他密钥整抹", "id_rsa",
			"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END-----\n", "BEGIN RSA", ""},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			output := string(RedactShadowBytes(testCase.relative, []byte(testCase.content)))

			if strings.Contains(output, testCase.secret) {
				t.Fatalf("密钥不该出现：%q", output)
			}
			if testCase.preserved != "" && !strings.Contains(output, testCase.preserved) {
				t.Fatalf("应保留 %q：%q", testCase.preserved, output)
			}
			// **输出非空**（文件仍是文件）
			if output == "" {
				t.Fatal("输出不该为空")
			}
		})
	}
}
