package tools

import (
	"strings"
	"testing"
)

func TestLspConfigConstants(t *testing.T) {
	// 与 config.py:13-19 一致
	if LSPEnvPrefix != "CHIRON_LSP_" {
		t.Fatalf("前缀不对：%q", LSPEnvPrefix)
	}
	if LSPDefaultRequestTimeout != 20.0 {
		t.Fatalf("默认超时应为 20.0，实际 %v", LSPDefaultRequestTimeout)
	}
	if LSPDefaultKillGrace != 2.0 {
		t.Fatalf("默认宽限应为 2.0，实际 %v", LSPDefaultKillGrace)
	}
	if LSPEnvSuffix != "_ENV" {
		t.Fatalf("后缀不对：%q", LSPEnvSuffix)
	}

	// 30 个扩展名
	if len(LanguageBySuffix) != 30 {
		t.Fatalf("应有 30 个扩展名映射，实际 %d", len(LanguageBySuffix))
	}
}

// ---------- 语言归一化 ----------

func TestNormalizeLanguage(t *testing.T) {
	cases := map[string]string{
		"python":     "python",
		"PYTHON":     "python",
		"  Python  ": "python",
		"c-cpp":      "c_cpp", // 连字符转下划线
		"c cpp":      "c_cpp", // 空格转下划线
		"typescript": "typescript",
		"c++":        "c++", // 加号允许
		"obj-c":      "obj_c",
	}

	for input, want := range cases {
		got, err := NormalizeLanguage(input)
		if err != nil {
			t.Errorf("%q 不该报错：%v", input, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeLanguage(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestNormalizeLanguageInvalid(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		"-leading-dash",           // 连字符开头，转成 _ 后是 _leading_dash，不匹配正则
		"with space ok",           // 空格转下划线后合法，所以这个要通过——换一个
		"123",                     // 数字开头是允许的
		"UPPER-I-Should-Be-Lower", // 转小写后合法
	}

	// 真正非法的：以特殊字符开头
	trulyInvalid := []string{
		"",
		"_leading",
		".leading",
		"+leading",
	}

	for _, input := range trulyInvalid {
		if _, err := NormalizeLanguage(input); err == nil {
			t.Errorf("%q 应报错", input)
		}
	}

	// 空串错误消息应提到 language
	_, err := NormalizeLanguage("")
	if err == nil || !strings.Contains(err.Error(), "language") {
		t.Fatalf("错误应说明：%v", err)
	}

	_ = invalid
}

// 数字开头是合法的。
func TestNormalizeLanguageNumericStart(t *testing.T) {
	got, err := NormalizeLanguage("123lang")
	if err != nil {
		t.Fatalf("数字开头应合法：%v", err)
	}
	if got != "123lang" {
		t.Fatalf("应原样：%q", got)
	}
}

// ---------- 环境变量名 ----------

func TestLSPEnvVarName(t *testing.T) {
	cases := map[string]string{
		"python":     "CHIRON_LSP_PYTHON",
		"TypeScript": "CHIRON_LSP_TYPESCRIPT",
		"c-cpp":      "CHIRON_LSP_C_CPP",
	}
	for language, want := range cases {
		got, err := LSPEnvVarName(language)
		if err != nil {
			t.Errorf("%q 不该报错：%v", language, err)
			continue
		}
		if got != want {
			t.Errorf("LSPEnvVarName(%q) = %q，期望 %q", language, got, want)
		}
	}

	// 空语言报错
	if _, err := LSPEnvVarName(""); err == nil {
		t.Fatal("空语言应报错")
	}
}

// ---------- 扩展名推断 ----------

func TestLanguageForPath(t *testing.T) {
	cases := map[string]string{
		"main.py":     "python",
		"types.pyi":   "python",
		"app.ts":      "typescript",
		"app.tsx":     "typescript",
		"index.js":    "javascript",
		"main.go":     "go",
		"lib.rs":      "rust",
		"Main.java":   "java",
		"a.kt":        "kotlin",
		"a.cs":        "csharp",
		"a.rb":        "ruby",
		"a.php":       "php",
		"a.lua":       "lua",
		"a.swift":     "swift",
		"a.c":         "c_cpp",
		"a.h":         "c_cpp",
		"a.cpp":       "c_cpp",
		"a.hpp":       "c_cpp",
		"config.json": "json",
		"config.yaml": "yaml",
		"config.yml":  "yaml",
		"style.css":   "css",
		"index.html":  "html",
	}

	for path, want := range cases {
		got, err := LanguageForPath(path)
		if err != nil {
			t.Errorf("%q 不该报错：%v", path, err)
			continue
		}
		if got != want {
			t.Errorf("LanguageForPath(%q) = %q，期望 %q", path, got, want)
		}
	}
}

// 大小写不敏感。
func TestLanguageForPathCase(t *testing.T) {
	if got, _ := LanguageForPath("MAIN.PY"); got != "python" {
		t.Fatalf("大写扩展名应识别：%q", got)
	}
}

// **推不出来就报错**：猜一个语言会让用户拿到完全无关的服务器。
func TestLanguageForPathUnknown(t *testing.T) {
	unknown := []string{
		"file.xyz",
		"noextension",
		"file.",
	}

	for _, path := range unknown {
		_, err := LanguageForPath(path)
		if err == nil {
			t.Errorf("%q 应报错", path)
		}
		if !strings.Contains(err.Error(), "无法从扩展名推断") {
			t.Errorf("错误应说明：%v", err)
		}
	}

	// 错误消息应列出已识别的语言
	_, err := LanguageForPath("x.xyz")
	if !strings.Contains(err.Error(), "python") {
		t.Fatalf("应列出已知语言：%v", err)
	}
}

// 带目录的路径。
func TestLanguageForPathWithDir(t *testing.T) {
	got, err := LanguageForPath("/some/dir/main.py")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "python" {
		t.Fatalf("应识别：%q", got)
	}
}

// ---------- 命令分词 ----------

func TestSplitCommand(t *testing.T) {
	// 简单命令
	parts, err := SplitCommand("pylsp --stdio")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(parts) != 2 || parts[0] != "pylsp" || parts[1] != "--stdio" {
		t.Fatalf("分词不对：%v", parts)
	}

	// 空命令
	if _, err := SplitCommand(""); err == nil {
		t.Fatal("空命令应报错")
	}
	if _, err := SplitCommand("   "); err == nil {
		t.Fatal("空白命令应报错")
	}
}

// 带引号的参数。
func TestSplitCommandWithQuotes(t *testing.T) {
	parts, err := SplitCommand(`node "/path with space/server.js" --stdio`)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(parts) != 3 {
		t.Fatalf("应有 3 个部分：%v", parts)
	}
	if parts[1] != "/path with space/server.js" {
		t.Fatalf("引号应被剥离：%q", parts[1])
	}
}

// ---------- 环境变量对 ----------

func TestParseEnvPairs(t *testing.T) {
	pairs, err := ParseEnvPairs("A=1;B=2", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(pairs) != 2 {
		t.Fatalf("应有 2 对：%v", pairs)
	}
	if pairs["A"] != "1" || pairs["B"] != "2" {
		t.Fatalf("值不对：%v", pairs)
	}
}

// 值里可以含等号。
func TestParseEnvPairsValueWithEquals(t *testing.T) {
	pairs, err := ParseEnvPairs("URL=http://a?b=c", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if pairs["URL"] != "http://a?b=c" {
		t.Fatalf("值应保留等号：%q", pairs["URL"])
	}
}

// 空段被跳过。
func TestParseEnvPairsSkipEmpty(t *testing.T) {
	pairs, err := ParseEnvPairs("A=1;;B=2;", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(pairs) != 2 {
		t.Fatalf("应只有 2 对：%v", pairs)
	}
}

// **缺等号或空键要报错**。
func TestParseEnvPairsInvalid(t *testing.T) {
	invalid := []string{
		"NOEQUALS",
		"=value",
		"  =value",
		"A=1;BAD",
	}

	for _, raw := range invalid {
		_, err := ParseEnvPairs(raw, "TEST_VAR")
		if err == nil {
			t.Errorf("%q 应报错", raw)
		}
		if !strings.Contains(err.Error(), "TEST_VAR") {
			t.Errorf("错误应含变量名：%v", err)
		}
	}
}

// 空输入返回空 map。
func TestParseEnvPairsEmpty(t *testing.T) {
	pairs, err := ParseEnvPairs("", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(pairs) != 0 {
		t.Fatalf("应是空：%v", pairs)
	}
}

// ---------- 超时参数 ----------

func TestLSPRequestTimeout(t *testing.T) {
	// 默认
	timeout, err := LSPRequestTimeout(map[string]string{})
	if err != nil || timeout != LSPDefaultRequestTimeout {
		t.Fatalf("应用默认值：%v %v", timeout, err)
	}

	// 显式设置
	timeout, err = LSPRequestTimeout(map[string]string{LSPEnvPrefix + "TIMEOUT": "30"})
	if err != nil || timeout != 30.0 {
		t.Fatalf("应用设置值：%v %v", timeout, err)
	}

	// 非法值
	if _, err := LSPRequestTimeout(map[string]string{LSPEnvPrefix + "TIMEOUT": "abc"}); err == nil {
		t.Fatal("非法值应报错")
	}

	// **有下限 0.1**
	if _, err := LSPRequestTimeout(map[string]string{LSPEnvPrefix + "TIMEOUT": "0.01"}); err == nil {
		t.Fatal("低于下限应报错")
	}
	if _, err := LSPRequestTimeout(map[string]string{LSPEnvPrefix + "TIMEOUT": "0.1"}); err != nil {
		t.Fatalf("恰好下限应通过：%v", err)
	}
}

func TestLSPKillGrace(t *testing.T) {
	// 默认
	grace, err := LSPKillGrace(map[string]string{})
	if err != nil || grace != LSPDefaultKillGrace {
		t.Fatalf("应用默认值：%v %v", grace, err)
	}

	// **有下限 0.01**
	if _, err := LSPKillGrace(map[string]string{LSPEnvPrefix + "KILL_GRACE": "0.001"}); err == nil {
		t.Fatal("低于下限应报错")
	}
	if _, err := LSPKillGrace(map[string]string{LSPEnvPrefix + "KILL_GRACE": "0.01"}); err != nil {
		t.Fatalf("恰好下限应通过：%v", err)
	}
}

// ---------- 完整加载 ----------

// **不内置任何服务器命令**：必须显式配置。
func TestLoadServerConfigUnconfigured(t *testing.T) {
	_, err := LoadServerConfig("python", map[string]string{})
	if err == nil {
		t.Fatal("未配置应报错")
	}
	if !strings.Contains(err.Error(), "未配置语言服务器") {
		t.Fatalf("错误应说明：%v", err)
	}
	// 应提示环境变量名
	if !strings.Contains(err.Error(), "CHIRON_LSP_PYTHON") {
		t.Fatalf("应提示变量名：%v", err)
	}
	// 应说明不猜测
	if !strings.Contains(err.Error(), "不内置") {
		t.Fatalf("应说明不内置：%v", err)
	}
}

func TestLoadServerConfig(t *testing.T) {
	environ := map[string]string{
		"CHIRON_LSP_PYTHON":     "pylsp --stdio",
		"CHIRON_LSP_PYTHON_ENV": "PYTHONPATH=/src;VIRTUAL_ENV=/venv",
		"CHIRON_LSP_TIMEOUT":    "30",
		"CHIRON_LSP_KILL_GRACE": "5",
	}

	config, err := LoadServerConfig("python", environ)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if config.Language != "python" {
		t.Fatalf("语言不对：%q", config.Language)
	}
	if len(config.Command) != 2 || config.Command[0] != "pylsp" {
		t.Fatalf("命令不对：%v", config.Command)
	}
	if config.ExtraEnv["PYTHONPATH"] != "/src" {
		t.Fatalf("额外环境不对：%v", config.ExtraEnv)
	}
	if config.RequestTimeout != 30.0 {
		t.Fatalf("超时不对：%v", config.RequestTimeout)
	}
	if config.KillGrace != 5.0 {
		t.Fatalf("宽限不对：%v", config.KillGrace)
	}
}

// 语言键大小写不敏感。
func TestLoadServerConfigCaseInsensitive(t *testing.T) {
	environ := map[string]string{"CHIRON_LSP_TYPESCRIPT": "typescript-language-server --stdio"}

	config, err := LoadServerConfig("TypeScript", environ)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if config.Language != "typescript" {
		t.Fatalf("语言应归一化：%q", config.Language)
	}
}

// ---------- 配置查询 ----------

func TestIsLspConfigured(t *testing.T) {
	environ := map[string]string{"CHIRON_LSP_PYTHON": "pylsp"}

	if !IsLspConfigured("python", environ) {
		t.Fatal("python 应已配置")
	}
	if IsLspConfigured("go", environ) {
		t.Fatal("go 不该配置")
	}
	// 非法语言
	if IsLspConfigured("", environ) {
		t.Fatal("空语言不该算配置")
	}
}

func TestConfiguredLanguages(t *testing.T) {
	environ := map[string]string{
		"CHIRON_LSP_PYTHON":     "pylsp",
		"CHIRON_LSP_GO":         "gopls",
		"CHIRON_LSP_TIMEOUT":    "30",
		"CHIRON_LSP_KILL_GRACE": "5",
		"CHIRON_LSP_PYTHON_ENV": "A=1",
		"CHIRON_LSP_EMPTY":      "",
	}

	languages := ConfiguredLanguages(environ)
	if len(languages) != 2 {
		t.Fatalf("应有 2 个语言：%v", languages)
	}

	found := map[string]bool{}
	for _, language := range languages {
		found[language] = true
	}
	if !found["python"] || !found["go"] {
		t.Fatalf("语言列表不对：%v", languages)
	}
}

// ---------- 配置字典 ----------

// **不暴露完整命令**：启动参数可能含令牌。
func TestLspConfigDictTruncates(t *testing.T) {
	config := LspServerConfig{
		Language: "python",
		Command:  []string{"server", "--token", "secret-token", "--other"},
		ExtraEnv: map[string]string{"KEY": "value"},
	}

	dict := config.Dict()
	command := dict["command"].([]string)

	// **只给命令名**：参数任何位置都可能有密钥
	if len(command) != 1 {
		t.Fatalf("只应给命令名：%v", command)
	}
	if command[0] != "server" {
		t.Fatalf("命令名不对：%v", command)
	}
	// 参数个数另给
	if dict["command_argv_count"] != 4 {
		t.Fatalf("应给出参数个数：%v", dict["command_argv_count"])
	}
	// 密钥不该出现在任何字段
	for _, value := range dict {
		if text, ok := value.(string); ok && text == "secret-token" {
			t.Fatal("不该暴露密钥")
		}
	}

	// extra_env 只给键名
	keys := dict["extra_env_keys"].([]string)
	if len(keys) != 1 || keys[0] != "KEY" {
		t.Fatalf("应只给键名：%v", keys)
	}
}

// ---------- 端到端 ----------

// 从文件路径到加载配置的完整链路。
func TestLspConfigEndToEnd(t *testing.T) {
	environ := map[string]string{
		"CHIRON_LSP_PYTHON": "pylsp --stdio",
	}

	// 1. 从路径推断语言
	language, err := LanguageForPath("src/main.py")
	if err != nil {
		t.Fatalf("推断失败：%v", err)
	}

	// 2. 加载配置
	config, err := LoadServerConfig(language, environ)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}

	if config.Language != "python" {
		t.Fatalf("语言不对：%q", config.Language)
	}
	if len(config.Command) != 2 {
		t.Fatalf("命令不对：%v", config.Command)
	}
}
