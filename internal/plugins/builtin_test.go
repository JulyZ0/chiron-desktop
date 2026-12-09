package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/market"
)

func TestBuiltinConstants(t *testing.T) {
	if BuiltinSource != market.SourceBuiltin {
		t.Fatalf("来源常量不对：%q", BuiltinSource)
	}
	if XerjDefaultURL != "http://127.0.0.1:9200" {
		t.Fatalf("默认地址不对：%q", XerjDefaultURL)
	}
	if XerjPluginName != "xerj" {
		t.Fatalf("插件名不对：%q", XerjPluginName)
	}
	if BrokerCallTimeoutSeconds != 60.0 {
		t.Fatalf("调用超时不对：%v", BrokerCallTimeoutSeconds)
	}
	if BrokerDiscoverTimeoutSeconds != 30.0 {
		t.Fatalf("发现超时不对：%v", BrokerDiscoverTimeoutSeconds)
	}
	if BrokerDefaultURL != "http://127.0.0.1:8001" {
		t.Fatalf("broker 默认地址不对：%q", BrokerDefaultURL)
	}
	if BrokerTokenHeader != "X-Internal-Token" {
		t.Fatalf("令牌头不对：%q", BrokerTokenHeader)
	}
}

// ---------- 内置插件 ----------

// **默认地址兜底 + 只读 + 显式黑名单**。
func TestXerjPlugins(t *testing.T) {
	// 空配置 → 默认地址
	plugins := XerjPlugins("")
	if len(plugins) != 1 {
		t.Fatalf("应有 1 个：%d", len(plugins))
	}
	plugin := plugins[0]
	if plugin.Name != XerjPluginName {
		t.Fatalf("名字不对：%q", plugin.Name)
	}
	// **地址进环境变量**
	if plugin.Env[XerjURLEv] != XerjDefaultURL {
		t.Fatalf("应用默认地址：%q", plugin.Env[XerjURLEv])
	}
	// **反馈开关关掉**
	if plugin.Env[XerjDisableFeedbackEnv] != "true" {
		t.Fatalf("应关反馈：%q", plugin.Env[XerjDisableFeedbackEnv])
	}
	// **默认只读**
	if !plugin.ReadOnly {
		t.Fatal("应默认只读")
	}
	// **写操作工具必须显式禁用**
	if len(plugin.DenyTools) != 2 {
		t.Fatalf("应禁 2 个工具：%v", plugin.DenyTools)
	}
	joined := strings.Join(plugin.DenyTools, ",")
	for _, denied := range []string{"field_report", "corpus_feedback"} {
		if !strings.Contains(joined, denied) {
			t.Errorf("应禁 %q：%v", denied, plugin.DenyTools)
		}
	}
	if plugin.InstallHint == "" {
		t.Fatal("应有安装提示")
	}

	// 显式配置覆盖
	plugins = XerjPlugins("  http://custom:9999  ")
	if plugins[0].Env[XerjURLEv] != "http://custom:9999" {
		t.Fatalf("应去空白：%q", plugins[0].Env[XerjURLEv])
	}
}

// 每条参数都是独立的。
func TestXerjPluginArgs(t *testing.T) {
	plugin := XerjPlugins("")[0]

	if len(plugin.Args) != 2 {
		t.Fatalf("应有 2 个参数：%v", plugin.Args)
	}
	if plugin.Args[0] != "mcp" || plugin.Args[1] != "--disable-feedback" {
		t.Fatalf("参数不对：%v", plugin.Args)
	}
}

// **命令在 PATH 上才算可用**。
func TestBuiltinPluginLookPath(t *testing.T) {
	plugin := XerjPlugins("")[0]

	// 找到
	found := func(string) (string, bool) { return "/usr/bin/xerj", true }
	if plugin.ResolveCommand(found) != "/usr/bin/xerj" {
		t.Fatal("应解析成功")
	}
	if !plugin.IsAvailable(found) {
		t.Fatal("应可用")
	}

	// **找不到**
	missing := func(string) (string, bool) { return "", false }
	if plugin.ResolveCommand(missing) != "" {
		t.Fatal("应返回空")
	}
	if plugin.IsAvailable(missing) {
		t.Fatal("不该可用")
	}

	// nil lookPath 安全
	if plugin.ResolveCommand(nil) != "" {
		t.Fatal("nil 应返回空")
	}
}

// **不可用时要给出安装提示**。
func TestAvailableBuiltinPlugins(t *testing.T) {
	plugins := XerjPlugins("")

	// 可用
	available, unavailable := AvailableBuiltinPlugins(plugins, func(string) (string, bool) {
		return "/bin/xerj", true
	})
	if len(available) != 1 || len(unavailable) != 0 {
		t.Fatalf("应全部可用：%d/%d", len(available), len(unavailable))
	}

	// **不可用**
	available, unavailable = AvailableBuiltinPlugins(plugins, func(string) (string, bool) {
		return "", false
	})
	if len(available) != 0 {
		t.Fatalf("不该可用：%v", available)
	}
	if len(unavailable) != 1 {
		t.Fatalf("应报告不可用：%d", len(unavailable))
	}
	if unavailable[0].Name != XerjPluginName {
		t.Fatalf("名字不对：%q", unavailable[0].Name)
	}

	// 消息含安装提示
	message := unavailable[0].Message()
	if !strings.Contains(message, XerjPluginName) {
		t.Fatalf("应含插件名：%q", message)
	}
	if !strings.Contains(message, "PATH") {
		t.Fatalf("应说明 PATH：%q", message)
	}
	if !strings.Contains(message, "xerj.org") {
		t.Fatalf("应含安装链接：%q", message)
	}
}

// **缺安装提示时给兜底文案**。
func TestUnavailableBuiltinFallbackHint(t *testing.T) {
	unavailable := UnavailableBuiltin{Name: "p", Command: "c"}

	message := unavailable.Message()

	if !strings.Contains(message, XerjFallbackInstallHint) {
		t.Fatalf("应用兜底：%q", message)
	}
}

// **命令名与插件名用于与用户配置比对**。
func TestBuiltinCommandsAndNames(t *testing.T) {
	plugins := XerjPlugins("")

	commands := BuiltinCommands(plugins)
	if len(commands) != 1 || commands[0] != "xerj" {
		t.Fatalf("命令不对：%v", commands)
	}

	names := BuiltinNames(plugins)
	if len(names) != 1 || names[0] != XerjPluginName {
		t.Fatalf("名字不对：%v", names)
	}

	// 空命令过滤
	withEmpty := []BuiltinPlugin{{Name: "a", Command: ""}, {Name: "b", Command: "x"}}
	if got := BuiltinCommands(withEmpty); len(got) != 1 {
		t.Fatalf("应过滤空命令：%v", got)
	}
}

func TestDescribeBuiltinPlugin(t *testing.T) {
	desc := DescribeBuiltinPlugin(XerjPlugins("")[0])

	if !strings.Contains(desc, XerjPluginName) {
		t.Fatalf("应含名字：%q", desc)
	}
	if !strings.Contains(desc, "read-only") {
		t.Fatalf("应标只读：%q", desc)
	}
	if !strings.Contains(desc, "deny=") {
		t.Fatalf("应含黑名单：%q", desc)
	}

	// 可写插件
	desc = DescribeBuiltinPlugin(BuiltinPlugin{Name: "p", Command: "c"})
	if !strings.Contains(desc, "read-write") {
		t.Fatalf("应是可写：%q", desc)
	}
}

// ---------- 扩展描述登记处 ----------

// **先清空再写入**（追加会重复）。
func TestDeploymentRegistry(t *testing.T) {
	ResetDeploymentDescriptors()

	// 初始为空
	if got := DeploymentDescriptors(); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// 写入
	RecordDeploymentDescriptors([]market.ExtensionDescriptor{
		{ID: "a", Version: "1"},
		{ID: "b", Version: "2"},
	})
	if got := DeploymentDescriptors(); len(got) != 2 {
		t.Fatalf("应有 2 个：%d", len(got))
	}

	// **再次写入是替换而不是追加**
	RecordDeploymentDescriptors([]market.ExtensionDescriptor{{ID: "c"}})
	got := DeploymentDescriptors()
	if len(got) != 1 {
		t.Fatalf("应替换成 1 个：%d", len(got))
	}
	if got[0].ID != "c" {
		t.Fatalf("内容不对：%q", got[0].ID)
	}

	// 清空
	ResetDeploymentDescriptors()
	if got := DeploymentDescriptors(); len(got) != 0 {
		t.Fatalf("应清空：%v", got)
	}

	// nil 也安全
	RecordDeploymentDescriptors(nil)
	if got := DeploymentDescriptors(); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **返回副本**。
func TestDeploymentRegistryReturnsCopy(t *testing.T) {
	ResetDeploymentDescriptors()
	RecordDeploymentDescriptors([]market.ExtensionDescriptor{{ID: "original"}})

	first := DeploymentDescriptors()
	first[0] = market.ExtensionDescriptor{ID: "mutated"}

	// **内部状态不受影响**
	second := DeploymentDescriptors()
	if second[0].ID != "original" {
		t.Fatalf("应是副本：%q", second[0].ID)
	}

	ResetDeploymentDescriptors()
}

// ---------- 内置描述符 ----------

// **provides 是交叉验证的结果**。
func TestBuiltinDescriptorsCrossValidation(t *testing.T) {
	input := BuiltinDescriptorInput{
		Packages: []ZcodePackage{
			// 声明 skills 但目录不在技能根里
			{Name: "pkgs-with-missing-skill", Version: "1",
				LicenseStatus: ZcodeLicenseOK, Path: "/pkg/a", Skills: "skills"},
			// 声明 skills 且目录在技能根里
			{Name: "pkg-with-skill", Version: "2",
				LicenseStatus: ZcodeLicenseOK, Path: "/pkg/b", Skills: "skills"},
			// 有命令
			{Name: "pkg-with-cmd", Version: "3",
				LicenseStatus: ZcodeLicenseOK, Path: "/pkg/c"},
			// 两者都有
			{Name: "pkg-both", Version: "4",
				LicenseStatus: ZcodeLicenseOK, Path: "/pkg/d", Skills: "skills"},
		},
		SkillRoots: []string{
			filepath.Join("/pkg/b", "skills"),
			filepath.Join("/pkg/d", "skills"),
		},
		CommandPlugins: []string{"pkg-with-cmd", "pkg-both"},
	}

	descriptors := BuiltinDescriptors(input)

	if len(descriptors) != 4 {
		t.Fatalf("应有 4 个：%d", len(descriptors))
	}

	// **第一个：什么都没提供**（声明了 skills 但根不在集合里）
	if len(descriptors[0].Provides) != 0 {
		t.Fatalf("不该声明能力：%v", descriptors[0].Provides)
	}

	// 第二个：只有 skill
	if len(descriptors[1].Provides) != 1 ||
		descriptors[1].Provides[0] != market.ProvideSkill {
		t.Fatalf("应只有 skill：%v", descriptors[1].Provides)
	}

	// 第三个：只有 command
	if len(descriptors[2].Provides) != 1 ||
		descriptors[2].Provides[0] != market.ProvideCommand {
		t.Fatalf("应只有 command：%v", descriptors[2].Provides)
	}

	// **第四个：两者都有**
	if len(descriptors[3].Provides) != 2 {
		t.Fatalf("应两者都有：%v", descriptors[3].Provides)
	}
}

// **不可加载的包不声明 skill**。
func TestBuiltinDescriptorsUnloadable(t *testing.T) {
	input := BuiltinDescriptorInput{
		Packages: []ZcodePackage{
			{Name: "blocked", Version: "1",
				LicenseStatus: ZcodeLicenseBlocked, Path: "/pkg/a", Skills: "skills"},
		},
		SkillRoots: []string{filepath.Join("/pkg/a", "skills")},
	}

	descriptors := BuiltinDescriptors(input)

	if len(descriptors) != 1 {
		t.Fatalf("应有 1 个：%d", len(descriptors))
	}
	// **许可被阻 → 不声明能力，但描述符仍在**
	if len(descriptors[0].Provides) != 0 {
		t.Fatalf("不该声明能力：%v", descriptors[0].Provides)
	}
}

// **executable 恒为 false，entry 用相对路径**。
func TestBuiltinDescriptorsFields(t *testing.T) {
	input := BuiltinDescriptorInput{
		Packages: []ZcodePackage{{
			Name:          "p",
			Version:       "1.0",
			LicenseStatus: ZcodeLicenseOK,
			Path:          "/abs/pkg",
			RelativePath:  "rel/pkg",
			SHA256:        "abc123",
		}},
	}

	descriptor := BuiltinDescriptors(input)[0]

	if descriptor.Executable {
		t.Fatal("内置包不该可执行")
	}
	// **相对路径而不是绝对路径**
	if descriptor.Entry != "rel/pkg" {
		t.Fatalf("应用相对路径：%q", descriptor.Entry)
	}
	if descriptor.Source != BuiltinSource {
		t.Fatalf("来源不对：%q", descriptor.Source)
	}
	if descriptor.Integrity.SHA256 != "abc123" {
		t.Fatalf("哈希不对：%q", descriptor.Integrity.SHA256)
	}
}

// 空输入。
func TestBuiltinDescriptorsEmpty(t *testing.T) {
	if got := BuiltinDescriptors(BuiltinDescriptorInput{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// 合并。
func TestAllDescriptors(t *testing.T) {
	ResetDeploymentDescriptors()
	RecordDeploymentDescriptors([]market.ExtensionDescriptor{{ID: "deploy-1"}})

	all := AllDescriptors(BuiltinDescriptorInput{
		Packages: []ZcodePackage{{Name: "builtin-1", LicenseStatus: ZcodeLicenseOK}},
	})

	// **部署级在前，内置在后**
	if len(all) != 2 {
		t.Fatalf("应有 2 个：%d", len(all))
	}
	if all[0].ID != "deploy-1" {
		t.Fatalf("部署级应在前：%q", all[0].ID)
	}
	if all[1].ID != "builtin-1" {
		t.Fatalf("内置应在后：%q", all[1].ID)
	}

	ResetDeploymentDescriptors()
}

func TestDescribeDescriptor(t *testing.T) {
	desc := DescribeDescriptor(market.ExtensionDescriptor{
		ID:         "p",
		Version:    "1.0",
		Source:     BuiltinSource,
		Provides:   []string{market.ProvideSkill, market.ProvideCommand},
		Executable: false,
	})

	if !strings.Contains(desc, "p@1.0") {
		t.Fatalf("应含 id@版本：%q", desc)
	}
	if !strings.Contains(desc, "skill+command") {
		t.Fatalf("应含能力：%q", desc)
	}
	if !strings.Contains(desc, "declarative") {
		t.Fatalf("应标声明式：%q", desc)
	}

	// 无能力
	empty := DescribeDescriptor(market.ExtensionDescriptor{ID: "x"})
	if !strings.Contains(empty, "(none)") {
		t.Fatalf("应说无：%q", empty)
	}
	// 可执行
	exec := DescribeDescriptor(market.ExtensionDescriptor{ID: "x", Executable: true})
	if !strings.Contains(exec, "executable") {
		t.Fatalf("应标可执行：%q", exec)
	}
}

// ---------- broker ----------

// **去尾斜杠**。
func TestBrokerEndpoint(t *testing.T) {
	// 空 → 默认
	if got := BrokerEndpoint(""); got != BrokerDefaultURL {
		t.Fatalf("应用默认：%q", got)
	}
	// 尾斜杠
	if got := BrokerEndpoint("http://x/"); got != "http://x" {
		t.Fatalf("应去尾斜杠：%q", got)
	}
	// 多尾斜杠
	if got := BrokerEndpoint("http://x///"); got != "http://x" {
		t.Fatalf("应全去：%q", got)
	}
	// 空白
	if got := BrokerEndpoint("  http://x  "); got != "http://x" {
		t.Fatalf("应去空白：%q", got)
	}
}

func TestValidateBrokerURL(t *testing.T) {
	// 默认地址合法
	if err := ValidateBrokerURL(""); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if err := ValidateBrokerURL("http://127.0.0.1:8001"); err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **缺 scheme**
	if err := ValidateBrokerURL("127.0.0.1:8001"); err == nil {
		t.Fatal("缺 scheme 应报错")
	}
	// 纯路径
	if err := ValidateBrokerURL("/v1/mcp"); err == nil {
		t.Fatal("缺 host 应报错")
	}
}

func TestBrokerListToolsPayload(t *testing.T) {
	payload := BrokerListToolsPayload("user-1", "server-a")

	if payload["user_id"] != "user-1" {
		t.Fatalf("用户不对：%v", payload)
	}
	if payload["server_name"] != "server-a" {
		t.Fatalf("服务器不对：%v", payload)
	}
}

// **缺失或非数组 → 空**。
func TestBrokerListToolsResult(t *testing.T) {
	// 正常
	result := BrokerListToolsResult(map[string]any{
		"tools": []any{
			map[string]any{"name": "a"},
			map[string]any{"name": "b"},
			"not-an-object",
		},
	})
	if len(result) != 2 {
		t.Fatalf("应有 2 个：%v", result)
	}

	// **缺字段**
	if got := BrokerListToolsResult(map[string]any{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	// nil 值
	if got := BrokerListToolsResult(map[string]any{"tools": nil}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	// **非数组**
	if got := BrokerListToolsResult(map[string]any{"tools": "x"}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **nil args 变空对象**。
func TestBrokerCallPayload(t *testing.T) {
	payload := BrokerCallPayload(BrokerCallInput{
		UserID:     "u1",
		ToolName:   "read_file",
		Args:       nil,
		ServerName: "s1",
		TenantID:   42,
		SessionID:  "sess",
		ToolCallID: "call-1",
	})

	// **八个字段**
	if len(payload) != 8 {
		t.Fatalf("应有 8 个字段：%d", len(payload))
	}
	if payload["user_id"] != "u1" || payload["tool_name"] != "read_file" {
		t.Fatalf("字段不对：%v", payload)
	}
	if payload["tenant_id"] != 42 {
		t.Fatalf("租户不对：%v", payload)
	}
	// **args 是空对象而不是 nil**
	args, isMap := payload["arguments"].(map[string]any)
	if !isMap || len(args) != 0 {
		t.Fatalf("args 应是空对象：%v", payload["arguments"])
	}
	// **默认 tools_mode**
	if payload["tools_mode"] != DefaultBrokerToolsMode {
		t.Fatalf("应用默认模式：%v", payload["tools_mode"])
	}
}

// 显式值覆盖。
func TestBrokerCallPayloadExplicit(t *testing.T) {
	payload := BrokerCallPayload(BrokerCallInput{
		Args:      map[string]any{"path": "a.txt"},
		ToolsMode: "manual",
	})

	args, _ := payload["arguments"].(map[string]any)
	if args["path"] != "a.txt" {
		t.Fatalf("args 应保留：%v", payload["arguments"])
	}
	if payload["tools_mode"] != "manual" {
		t.Fatalf("应保留显式模式：%v", payload["tools_mode"])
	}
}

func TestBrokerHTTPError(t *testing.T) {
	err := BrokerHTTPError(500, "boom")

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("应含状态码：%v", err)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("应含详情：%v", err)
	}

	// **空详情给占位**
	err = BrokerHTTPError(401, "")
	if !strings.Contains(err.Error(), "-") {
		t.Fatalf("应给占位：%v", err)
	}
}

// ---------- 端到端 ----------

// 内置插件 → 遮蔽 → 描述符的完整链路。
func TestBuiltinEndToEnd(t *testing.T) {
	plugins := XerjPlugins("")

	// 1. 假设命令可用
	available, unavailable := AvailableBuiltinPlugins(plugins, func(string) (string, bool) {
		return "/usr/local/bin/xerj", true
	})
	if len(available) != 1 || len(unavailable) != 0 {
		t.Fatal("应全部可用")
	}

	// 2. **内置名字用于遮蔽用户配置**
	userServers := []PoolServerRef{
		{Name: XerjPluginName, ReadOnly: true}, // 与内置同名
		{Name: "my-own", ReadOnly: false},
	}
	kept, removed := FilterShadowedServers(userServers, BuiltinNames(available))
	if removed != 1 {
		t.Fatalf("应遮蔽 1 个：%d", removed)
	}
	if len(kept) != 1 || kept[0].Name != "my-own" {
		t.Fatalf("保留的不对：%v", kept)
	}
	// **非只读走 broker**
	if !PoolShouldUseBroker(kept[0].ReadOnly) {
		t.Fatal("my-own 应走 broker")
	}

	// 3. 描述符
	ResetDeploymentDescriptors()
	descriptors := AllDescriptors(BuiltinDescriptorInput{})
	if len(descriptors) != 0 {
		t.Fatalf("无包时应空：%v", descriptors)
	}
}

// 从包到描述符的完整链路。
func TestBuiltinDescriptorsEndToEnd(t *testing.T) {
	ResetZcodeCache()
	ResetDeploymentDescriptors()

	root := t.TempDir()
	pkgDir := root + "/my-plugin"
	writeZcodeEndToEndPackage(t, root, pkgDir)

	// 1. 装载包
	pkgs := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: false})
	if len(pkgs) != 1 {
		t.Fatalf("应有 1 个包：%v", pkgs)
	}

	// 2. 技能根与命令插件
	skillRoots := EnabledZcodeSkillRoots(root)
	commands := LoadZcodeCommands(root)
	commandPlugins := make([]string, 0, len(commands))
	for _, command := range commands {
		commandPlugins = append(commandPlugins, command.Plugin)
	}

	// 3. 描述符
	descriptors := BuiltinDescriptors(BuiltinDescriptorInput{
		Packages:       pkgs,
		SkillRoots:     skillRoots,
		CommandPlugins: commandPlugins,
	})

	if len(descriptors) != 1 {
		t.Fatalf("应有 1 个描述符：%d", len(descriptors))
	}
	descriptor := descriptors[0]
	if descriptor.ID != "my-plugin" {
		t.Fatalf("id 不对：%q", descriptor.ID)
	}
	// **两者都提供**
	if len(descriptor.Provides) != 2 {
		t.Fatalf("应提供两种能力：%v", descriptor.Provides)
	}
}

// writeZcodeEndToEndPackage 造一个含技能与命令的插件包。
func writeZcodeEndToEndPackage(t *testing.T, root, pkgDir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(pkgDir, "skills", "deploy"), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.MkdirAll(filepath.Join(pkgDir, "commands"), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "commands", "build.md"),
		[]byte("---\ndescription: 构建\n---\nbody"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	manifest := `{"schema_version":1,"plugins":[{"name":"my-plugin","version":"1.0",
	"license":"MIT","license_status":"ok","path":"my-plugin",
	"skills":"skills","commands":"commands"}]}`
	if err := os.WriteFile(filepath.Join(root, ZcodeManifestName),
		[]byte(manifest), 0o644); err != nil {
		t.Fatalf("写清单失败：%v", err)
	}
}
