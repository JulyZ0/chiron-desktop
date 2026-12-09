package tools

import (
	"strings"
	"testing"
)

func TestGitSafeConfigBase(t *testing.T) {
	// 14 条基线
	if len(GitSafeConfigBase) != 14 {
		t.Fatalf("应有 14 条：%d", len(GitSafeConfigBase))
	}

	names := map[string]string{}
	for _, entry := range GitSafeConfigBase {
		names[entry[0]] = entry[1]
	}

	// **关键的执行通道必须都在**
	critical := []string{
		"core.hooksPath", "core.fsmonitor", "core.pager",
		"core.alternateRefsCommand", "credential.helper", "diff.external",
		"core.sshCommand", "core.gitProxy", "core.askPass", "gpg.program",
		"protocol.allow",
	}
	for _, name := range critical {
		if _, exists := names[name]; !exists {
			t.Errorf("缺少关键项 %q", name)
		}
	}

	// 必须置空的
	for _, name := range []string{
		"credential.helper", "diff.external", "core.sshCommand",
		"core.gitProxy", "core.askPass", "gpg.program", "core.alternateRefsCommand",
	} {
		if names[name] != "" {
			t.Errorf("%q 应置空，实际 %q", name, names[name])
		}
	}

	// protocol 默认全禁
	if names["protocol.allow"] != "never" {
		t.Fatalf("protocol.allow 应是 never：%q", names["protocol.allow"])
	}
}

func TestGitNetworkProtocols(t *testing.T) {
	if len(GitNetworkProtocols) != 5 {
		t.Fatalf("应有 5 个协议：%v", GitNetworkProtocols)
	}
	// **file 也在列表里**
	joined := strings.Join(GitNetworkProtocols, ",")
	for _, name := range []string{"file", "git", "http", "https", "ssh"} {
		if !strings.Contains(joined, name) {
			t.Errorf("缺少协议 %q", name)
		}
	}
}

// ---------- 安全配置 ----------

// 未放行网络：原样返回。
func TestGitSafeConfigDenied(t *testing.T) {
	config := GitSafeConfig(false)

	if len(config) != len(GitSafeConfigBase) {
		t.Fatalf("应原样返回：%d", len(config))
	}

	found := false
	for _, entry := range config {
		if entry[0] == "protocol.allow" && entry[1] == "never" {
			found = true
		}
	}
	if !found {
		t.Fatal("应有 protocol.allow=never")
	}
}

// 放行网络：改写协议策略。
func TestGitSafeConfigAllowed(t *testing.T) {
	config := GitSafeConfig(true)

	// **应比基线多**
	if len(config) <= len(GitSafeConfigBase) {
		t.Fatalf("应更长：%d vs %d", len(config), len(GitSafeConfigBase))
	}

	// 不应有重复的 protocol.allow
	count := 0
	hasNever := false
	for _, entry := range config {
		if entry[0] == "protocol.allow" {
			count++
			if entry[1] == "never" {
				hasNever = true
			}
		}
	}
	if count != 1 {
		t.Fatalf("protocol.allow 应只有一条：%d", count)
	}
	if !hasNever {
		t.Fatal("应保留 never 作为全局默认")
	}

	// 每个协议都有 always
	for _, name := range GitNetworkProtocols {
		key := "protocol." + name + ".allow"
		found := false
		for _, entry := range config {
			if entry[0] == key && entry[1] == "always" {
				found = true
			}
		}
		if !found {
			t.Errorf("缺少 %q", key)
		}
	}
}

// **返回的是副本**，改它不影响基线。
func TestGitSafeConfigReturnsCopy(t *testing.T) {
	config := GitSafeConfig(false)
	config[0][1] = "tampered"

	if GitSafeConfigBase[0][1] == "tampered" {
		t.Fatal("不该污染基线")
	}
}

func TestGitAllowProtocolEnv(t *testing.T) {
	// 未放行：空串
	if got := GitAllowProtocolEnv(false); got != "" {
		t.Fatalf("未放行应是空：%q", got)
	}

	// 放行：冒号分隔
	got := GitAllowProtocolEnv(true)
	if got != "file:git:http:https:ssh" {
		t.Fatalf("格式不对：%q", got)
	}
}

// ---------- 环境 ----------

// **只挑白名单键**。
func TestBuildGitEnvironment(t *testing.T) {
	base := map[string]string{
		"PATH":       "/usr/bin",
		"SYSTEMROOT": "C:\\Windows",
		"HOME":       "/home/user",      // 不在白名单
		"AWS_SECRET": "leaked",          // 不在白名单
		"GIT_DIR":    "/somewhere/else", // 不在白名单
	}

	env := BuildGitEnvironment(base, false, "/dev/null")

	// 白名单内的保留
	if env["PATH"] != "/usr/bin" {
		t.Fatalf("PATH 应保留：%q", env["PATH"])
	}
	if env["SYSTEMROOT"] != "C:\\Windows" {
		t.Fatalf("SYSTEMROOT 应保留：%q", env["SYSTEMROOT"])
	}

	// **白名单外的一律丢弃**
	for _, key := range []string{"HOME", "AWS_SECRET", "GIT_DIR"} {
		if _, exists := env[key]; exists {
			t.Errorf("%q 不该出现", key)
		}
	}
}

// **固定的十个变量必须无条件设置**。
func TestBuildGitEnvironmentFixedVars(t *testing.T) {
	env := BuildGitEnvironment(nil, false, "/dev/null")

	expected := map[string]string{
		"GIT_CONFIG_NOSYSTEM":    "1",
		"GIT_CONFIG_GLOBAL":      "/dev/null",
		"GIT_TERMINAL_PROMPT":    "0",
		"GIT_PAGER":              "cat",
		"PAGER":                  "cat",
		"GIT_OPTIONAL_LOCKS":     "0",
		"GIT_ALLOW_PROTOCOL":     "",
		"GIT_PROTOCOL_FROM_USER": "0",
		"LC_ALL":                 "C",
		"LANG":                   "C",
	}

	for key, want := range expected {
		if got := env[key]; got != want {
			t.Errorf("%q 应是 %q，实际 %q", key, want, got)
		}
	}
}

// **用户全局配置必须失效**。
func TestBuildGitEnvironmentIgnoresUserConfig(t *testing.T) {
	env := BuildGitEnvironment(nil, false, "/dev/null")

	if env["GIT_CONFIG_NOSYSTEM"] != "1" {
		t.Fatal("应忽略系统配置")
	}
	if env["GIT_CONFIG_GLOBAL"] != "/dev/null" {
		t.Fatal("应忽略全局配置")
	}
	if env["GIT_TERMINAL_PROMPT"] != "0" {
		t.Fatal("不该弹交互提示")
	}
}

// ---------- 配置覆盖 ----------

// **filter / diff 驱动必须被中和**。
func TestConfigOverrides(t *testing.T) {
	// 一条 filter.clean 记录
	configList := "filter.lfs.clean\ngit-lfs clean -- %f"

	overrides, err := ConfigOverrides(configList)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 应有 4 条（clean/smudge/process + required）
	if len(overrides) != 4 {
		t.Fatalf("应有 4 条：%d (%v)", len(overrides), overrides)
	}

	// 三条命令应置空
	for _, attribute := range []string{"clean", "smudge", "process"} {
		key := "filter.lfs." + attribute
		found := false
		for _, entry := range overrides {
			if entry[0] == key && entry[1] == "" {
				found = true
			}
		}
		if !found {
			t.Errorf("应中和 %q", key)
		}
	}

	// **required 必须是 false**
	found := false
	for _, entry := range overrides {
		if entry[0] == "filter.lfs.required" && entry[1] == "false" {
			found = true
		}
	}
	if !found {
		t.Fatal("required 应是 false")
	}
}

// diff 驱动只中和两条。
func TestConfigOverridesDiff(t *testing.T) {
	overrides, err := ConfigOverrides("diff.my.textconv\ncat")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if len(overrides) != 2 {
		t.Fatalf("应有 2 条：%d", len(overrides))
	}

	keys := make([]string, 0, 2)
	for _, entry := range overrides {
		keys = append(keys, entry[0])
	}
	joined := strings.Join(keys, ",")
	if !strings.Contains(joined, "diff.my.textconv") || !strings.Contains(joined, "diff.my.command") {
		t.Fatalf("键不对：%v", keys)
	}
}

// 驱动名保持原有大小写。
func TestConfigOverridesPreservesCase(t *testing.T) {
	overrides, err := ConfigOverrides("filter.LFS.clean\ncmd")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	found := false
	for _, entry := range overrides {
		if entry[0] == "filter.LFS.clean" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应保留大小写：%v", overrides)
	}
}

// 多个驱动要排序输出。
func TestConfigOverridesSorted(t *testing.T) {
	overrides, err := ConfigOverrides(
		"filter.zebra.clean\na\x00filter.alpha.clean\nb")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 第一条应是 alpha（排序在前）
	if overrides[0][0] != "filter.alpha.clean" {
		t.Fatalf("应排序：%v", overrides)
	}
}

// 无关配置忽略。
func TestConfigOverridesIgnoresUnrelated(t *testing.T) {
	overrides, err := ConfigOverrides("user.name\nSomeone\x00core.pager\nless")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if len(overrides) != 0 {
		t.Fatalf("不该产生覆盖：%v", overrides)
	}
}

// 空输入。
func TestConfigOverridesEmpty(t *testing.T) {
	overrides, err := ConfigOverrides("")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(overrides) != 0 {
		t.Fatalf("应是空：%v", overrides)
	}
}

// **格式错误要报错**。
func TestConfigOverridesMalformed(t *testing.T) {
	// 没有换行分隔
	_, err := ConfigOverrides("filter.lfs.clean")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("应说明：%v", err)
	}

	// 驱动名为空
	_, err = ConfigOverrides("filter..clean\ncmd")
	if err == nil {
		t.Fatal("应报错")
	}
}

// filter 里的非命令属性不算。
func TestConfigOverridesFilterNonCommand(t *testing.T) {
	// filter.lfs.required 不是命令属性
	overrides, err := ConfigOverrides("filter.lfs.required\ntrue")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(overrides) != 0 {
		t.Fatalf("不该产生覆盖：%v", overrides)
	}
}

// ---------- 禁用选项 ----------

func TestForbiddenGitOption(t *testing.T) {
	// 独立参数
	if got := ForbiddenGitOption([]string{"git", "-c", "x=y", "status"}); got != "-c" {
		t.Fatalf("应命中 -c：%q", got)
	}

	// 带等号
	if got := ForbiddenGitOption([]string{"git", "--config=x=y"}); got != "--config=x=y" {
		t.Fatalf("应命中等号形式：%q", got)
	}

	// **短选项带前缀（无等号）**
	if got := ForbiddenGitOption([]string{"git", "-ccore.hooksPath=/tmp/h"}); got == "" {
		t.Fatal("应命中 -c 前缀形式")
	}

	// 各长选项
	for _, option := range []string{
		"--exec-path", "--git-dir", "--work-tree", "--namespace",
		"--upload-pack", "--receive-pack", "--super-prefix",
	} {
		if got := ForbiddenGitOption([]string{"git", option, "x"}); got != option {
			t.Errorf("%q 应命中：%q", option, got)
		}
	}

	// 合法参数
	if got := ForbiddenGitOption([]string{"git", "status", "--short"}); got != "" {
		t.Fatalf("不该命中：%q", got)
	}
}

// **`--config` 不能按前缀匹配**（否则 --config 会被 --conf 误伤）。
func TestForbiddenGitOptionLongPrefix(t *testing.T) {
	// `--configuration` 不是禁用项
	if got := ForbiddenGitOption([]string{"--configuration"}); got != "" {
		t.Fatalf("不该命中：%q", got)
	}

	// 但 `--config=...` 要命中
	if got := ForbiddenGitOption([]string{"--config=a.b=c"}); got == "" {
		t.Fatal("应命中")
	}
}

// `-c` 前缀匹配不该误伤 `-cached` 之类——但按源行为会命中，
// 这里记录语义：任何以 -c 开头的短参数都拒绝。
func TestForbiddenGitOptionShortPrefixSemantics(t *testing.T) {
	// 单字符 -c 命中
	if got := ForbiddenGitOption([]string{"-c"}); got == "" {
		t.Fatal("应命中")
	}

	// -c 后面有任何内容都命中（短选项值可直贴）
	if got := ForbiddenGitOption([]string{"-cx"}); got == "" {
		t.Fatal("应命中")
	}

	// 别的短选项不命中
	if got := ForbiddenGitOption([]string{"-m", "message"}); got != "" {
		t.Fatalf("不该命中：%q", got)
	}
}

func TestForbiddenGitOptionEmpty(t *testing.T) {
	if got := ForbiddenGitOption(nil); got != "" {
		t.Fatalf("空应通过：%q", got)
	}
	if got := ForbiddenGitOption([]string{}); got != "" {
		t.Fatalf("空切片应通过：%q", got)
	}
}

// ---------- 配置参数构造 ----------

func TestBuildGitConfigArgs(t *testing.T) {
	args := BuildGitConfigArgs([][2]string{
		{"core.hooksPath", "/dev/null"},
		{"credential.helper", ""},
	})

	if len(args) != 4 {
		t.Fatalf("应有 4 个：%v", args)
	}
	if args[0] != "-c" {
		t.Fatalf("第一个应是 -c：%q", args[0])
	}
	if args[1] != "core.hooksPath=/dev/null" {
		t.Fatalf("第二项不对：%q", args[1])
	}
	// **空值也要写出来**
	if args[3] != "credential.helper=" {
		t.Fatalf("空值应写成 key=：%q", args[3])
	}
}

func TestDescribeGitPolicy(t *testing.T) {
	desc := DescribeGitPolicy(true)
	if !strings.Contains(desc, "allowed") {
		t.Fatalf("应说明允许：%q", desc)
	}
	if !strings.Contains(desc, "https") {
		t.Fatalf("应列出协议：%q", desc)
	}

	desc = DescribeGitPolicy(false)
	if !strings.Contains(desc, "disabled") {
		t.Fatalf("应说明禁用：%q", desc)
	}
}

// ---------- 端到端 ----------

// 完整加固链路：配置 + 环境 + 参数校验。
func TestGitHardeningEndToEnd(t *testing.T) {
	// 1. 生成本地覆盖（含中和 filter 驱动）
	repoConfig := "filter.lfs.clean\ngit-lfs clean -- %f"
	localOverrides, err := ConfigOverrides(repoConfig)
	if err != nil {
		t.Fatalf("应解析成功：%v", err)
	}

	// 2. 安全配置
	safeConfig := GitSafeConfig(false)

	// 3. 合并
	all := append(safeConfig, localOverrides...)
	args := BuildGitConfigArgs(all)
	if len(args) == 0 {
		t.Fatal("应构造出参数")
	}

	// 4. 校验「模型提供的子命令参数」不含禁用项
	//
	// **注意分层**：`-c` 在两层里语义相反。
	//   - 包装层：自己注入 `-c key=value`（安全配置）
	//   - 子命令层：**禁止模型传 `-c`**（会覆盖安全配置）
	//
	// 所以禁用项检查只应该跑在子命令部分。
	subcommandArgs := []string{"status", "--short"}
	if got := ForbiddenGitOption(subcommandArgs); got != "" {
		t.Fatalf("子命令不该含禁用项：%q", got)
	}

	// 而模型真要想自己传 -c 时必须被拦下
	if got := ForbiddenGitOption([]string{"-ccore.hooksPath=/tmp/evil", "status"}); got == "" {
		t.Fatal("应拦下模型提供的 -c")
	}

	// 5. 环境
	env := BuildGitEnvironment(map[string]string{
		"PATH": "/bin", "SECRET": "leak",
	}, false, "/dev/null")

	if _, exists := env["SECRET"]; exists {
		t.Fatal("不该带出 SECRET")
	}
	if env["GIT_CONFIG_GLOBAL"] != "/dev/null" {
		t.Fatal("应禁用全局配置")
	}

	// 6. 中和项里应有 lfs 的四条
	found := 0
	for _, entry := range localOverrides {
		if strings.HasPrefix(entry[0], "filter.lfs.") {
			found++
		}
	}
	if found != 4 {
		t.Fatalf("filter.lfs 应有 4 条：%d", found)
	}
}

// 网络放行时协议策略的完整链路。
func TestGitNetworkPolicyEndToEnd(t *testing.T) {
	// 1. 未放行
	denied := GitSafeConfig(false)
	protocolNever := 0
	for _, entry := range denied {
		if entry[0] == "protocol.allow" && entry[1] == "never" {
			protocolNever++
		}
	}
	if protocolNever != 1 {
		t.Fatal("应有全局 never")
	}
	if got := GitAllowProtocolEnv(false); got != "" {
		t.Fatalf("环境应是空：%q", got)
	}

	// 2. 放行
	allowed := GitSafeConfig(true)
	always := 0
	for _, entry := range allowed {
		if strings.HasSuffix(entry[0], ".allow") && entry[1] == "always" {
			always++
		}
	}
	if always != len(GitNetworkProtocols) {
		t.Fatalf("应有 %d 条 always：%d", len(GitNetworkProtocols), always)
	}
	if got := GitAllowProtocolEnv(true); !strings.Contains(got, "https") {
		t.Fatalf("环境应含 https：%q", got)
	}
}
