package plugins

import (
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/JulyZ0/chiron-desktop/internal/backends"
	endpoints "github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	netcfg "github.com/JulyZ0/chiron-desktop/internal/config/netcfg"
	"github.com/JulyZ0/chiron-desktop/internal/market"
)

// 内置插件的常量。对应 plugins/builtin.py。
const (
	// BuiltinSource 是内置来源标记。
	BuiltinSource = market.SourceBuiltin
	// XerjDefaultURL 是 XERJ 检索服务的默认地址。
	// XerjPluginName 是 XERJ 插件的名字。
	XerjPluginName = "xerj"
	// XerjURLEv 是传给 XERJ 的地址环境变量名。
	XerjURLEv = "XERJ_URL"
	// XerjDisableFeedbackEnv 是关闭反馈上报的环境变量名。
	XerjDisableFeedbackEnv = "XERJ_DISABLE_FEEDBACK"
	// XerjFallbackInstallHint 是缺安装提示时的兜底文案。
	XerjFallbackInstallHint = "见插件文档"
)

// XerjDefaultURL 由 netcfg 的本机端口得到（常量表达式做不到，改 var）。
var XerjDefaultURL = netcfg.LocalURL(netcfg.XerjPort)

// BuiltinPlugin 是一个内置插件定义。
type BuiltinPlugin struct {
	Name        string
	Command     string
	Args        []string
	Env         map[string]string
	Description string
	Version     string
	// ReadOnly 表示这个插件只做只读检索。
	//
	// **默认只读**：内置插件由引擎自带，不该让它们有能力改工作区。
	ReadOnly bool
	// DenyTools 是必须禁用的工具名。
	//
	// 即使 `ReadOnly` 为真也要显式列出写操作工具：
	// 「只读」是一个声明，`DenyTools` 是具体的执行约束。
	// 声明与约束之间要有落地的执行点，否则「只读」只是文案。
	DenyTools   []string
	InstallHint string
}

// LookPath 是「命令是否在 PATH 上」的注入点。
type LookPath func(command string) (string, bool)

// ResolveCommand 解析可执行路径。
func (p BuiltinPlugin) ResolveCommand(lookPath LookPath) string {
	if p.Command == "" || lookPath == nil {
		return ""
	}
	path, found := lookPath(p.Command)
	if !found {
		return ""
	}
	return path
}

// IsAvailable 判断插件是否可用。
func (p BuiltinPlugin) IsAvailable(lookPath LookPath) bool {
	return p.ResolveCommand(lookPath) != ""
}

// XerjPlugins 返回 XERJ 插件定义。
//
// 对应 `_xerj_plugins`。**配置的 URL 缺省时用本地默认地址**：
// 空串不该让插件连到一个空地址。
func XerjPlugins(configuredURL string) []BuiltinPlugin {
	address := strings.TrimSpace(configuredURL)
	if address == "" {
		address = XerjDefaultURL
	}

	return []BuiltinPlugin{{
		Name:        XerjPluginName,
		Command:     "xerj",
		Args:        []string{"mcp", "--disable-feedback"},
		Env:         map[string]string{XerjURLEv: address, XerjDisableFeedbackEnv: "true"},
		Description: "XERJ 只读代码检索（符号级搜索 / 跨项目参考实现 / 语义检索）",
		ReadOnly:    true,
		// **反馈类工具必须显式禁用**
		DenyTools:   []string{"field_report", "corpus_feedback"},
		InstallHint: endpoints.XerjDocs + " （或 `xerj` 需在 PATH 上）",
	}}
}

// BuiltinPlugins 返回全部内置插件定义。
func BuiltinPlugins(configuredXerjURL string) []BuiltinPlugin {
	return append([]BuiltinPlugin{}, XerjPlugins(configuredXerjURL)...)
}

// UnavailableBuiltin 是一条不可用插件的说明。
type UnavailableBuiltin struct {
	Name        string
	Command     string
	InstallHint string
}

// Message 返回不可用的告警句。
func (u UnavailableBuiltin) Message() string {
	hint := u.InstallHint
	if hint == "" {
		hint = XerjFallbackInstallHint
	}
	return fmt.Sprintf("内置插件 %s 跳过：命令 %q 不在 PATH 上（安装：%s）",
		u.Name, u.Command, hint)
}

// AvailableBuiltinPlugins 过滤出可用的内置插件。
//
// 对应 `available_builtin_plugins`。返回 (可用列表, 不可用说明)。
//
// **不可用时要给出安装提示**：静默跳过会让运维以为插件装了
// 但没生效，而「怎么装」就写在那条日志里。
func AvailableBuiltinPlugins(plugins []BuiltinPlugin, lookPath LookPath) (
	available []BuiltinPlugin, unavailable []UnavailableBuiltin) {

	for _, plugin := range plugins {
		if plugin.IsAvailable(lookPath) {
			available = append(available, plugin)
			continue
		}
		unavailable = append(unavailable, UnavailableBuiltin{
			Name:        plugin.Name,
			Command:     plugin.Command,
			InstallHint: plugin.InstallHint,
		})
	}
	return available, unavailable
}

// BuiltinCommands 返回内置插件占用的命令名。
//
// 用于判断「用户配置里的命令是否与内置冲突」。
func BuiltinCommands(plugins []BuiltinPlugin) []string {
	out := make([]string, 0, len(plugins))
	for _, plugin := range plugins {
		if plugin.Command != "" {
			out = append(out, plugin.Command)
		}
	}
	sort.Strings(out)
	return out
}

// BuiltinNames 返回内置插件的名字。
//
// 与 `FilterShadowedServers` 对接：用户配置里同名的条目
// 会被内置实现遮蔽。
func BuiltinNames(plugins []BuiltinPlugin) []string {
	out := make([]string, 0, len(plugins))
	for _, plugin := range plugins {
		out = append(out, plugin.Name)
	}
	sort.Strings(out)
	return out
}

// DescribeBuiltinPlugin 返回插件的一行描述。
func DescribeBuiltinPlugin(plugin BuiltinPlugin) string {
	mode := "read-write"
	if plugin.ReadOnly {
		mode = "read-only"
	}
	denied := ""
	if len(plugin.DenyTools) > 0 {
		denied = fmt.Sprintf(", deny=[%s]", strings.Join(plugin.DenyTools, ", "))
	}
	return fmt.Sprintf("builtin %s (%s, %s%s)",
		plugin.Name, plugin.Command, mode, denied)
}

// ---------- 扩展描述登记处 ----------

// extensionRegistry 保存部署级描述符。
//
// 对应模块级 `_DEPLOYMENT`。Go 侧用结构体承载，
// 让测试可以建独立实例而不污染全局。
type extensionRegistry struct {
	mu         sync.RWMutex
	deployment []market.ExtensionDescriptor
}

var deploymentRegistry = &extensionRegistry{}

// RecordDeploymentDescriptors 替换部署级描述符。
//
// 对应 `record_deployment_descriptors`。**先清空再写入**：
// 追加会让每次装载都重复一遍，最终列表里同一个插件出现 N 次。
func (r *extensionRegistry) Record(descriptors []market.ExtensionDescriptor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deployment = make([]market.ExtensionDescriptor, len(descriptors))
	copy(r.deployment, descriptors)
}

// Reset 清空部署级描述符。
func (r *extensionRegistry) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deployment = nil
}

// Deployment 返回部署级描述符的副本。
//
// **返回副本**：调用方不该能改到登记处的状态。
func (r *extensionRegistry) Deployment() []market.ExtensionDescriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]market.ExtensionDescriptor, len(r.deployment))
	copy(out, r.deployment)
	return out
}

// RecordDeploymentDescriptors 替换全局的部署级描述符。
func RecordDeploymentDescriptors(descriptors []market.ExtensionDescriptor) {
	deploymentRegistry.Record(descriptors)
}

// ResetDeploymentDescriptors 清空全局的部署级描述符。
func ResetDeploymentDescriptors() {
	deploymentRegistry.Reset()
}

// DeploymentDescriptors 返回全局的部署级描述符。
func DeploymentDescriptors() []market.ExtensionDescriptor {
	return deploymentRegistry.Deployment()
}

// ---------- 内置描述符 ----------

// BuiltinDescriptorInput 是推导内置描述符所需的观测。
type BuiltinDescriptorInput struct {
	Packages       []ZcodePackage
	SkillRoots     []string
	CommandPlugins []string
}

// BuiltinDescriptors 从插件包推导内置描述符。
//
// 对应 `builtin_descriptors`。**`provides` 是交叉验证的结果，
// 不是照抄清单**：
//
//   - 清单声明了 `skills`，但只有那个目录**真的出现在
//     已解析的技能根里**才给 PROVIDE_SKILL
//   - 只有那个包**真的有命令被装载**才给 PROVIDE_COMMAND
//
// 不交叉验证的话，描述符会声称提供了一堆实际不存在的能力——
// 而诊断端点的价值就在于它是真的。
//
// `executable` 恒为 false：内置包只含技能与命令，都是声明式的。
// `entry` 用**相对路径**：绝对路径会泄漏宿主机布局。
func BuiltinDescriptors(input BuiltinDescriptorInput) []market.ExtensionDescriptor {
	skillRoots := make(map[string]struct{}, len(input.SkillRoots))
	for _, root := range input.SkillRoots {
		skillRoots[root] = struct{}{}
	}
	commandPlugins := make(map[string]struct{}, len(input.CommandPlugins))
	for _, name := range input.CommandPlugins {
		commandPlugins[name] = struct{}{}
	}

	out := make([]market.ExtensionDescriptor, 0, len(input.Packages))
	for _, pkg := range input.Packages {
		provides := make([]string, 0, 2)

		if pkg.Loadable() && pkg.Skills != "" && pkg.Path != "" {
			skillRoot := skillRootJoin(pkg.Path, pkg.Skills)
			if _, exists := skillRoots[skillRoot]; exists {
				provides = append(provides, market.ProvideSkill)
			}
		}
		if _, exists := commandPlugins[pkg.Name]; exists {
			provides = append(provides, market.ProvideCommand)
		}

		out = append(out, market.ExtensionDescriptor{
			ID:       pkg.Name,
			Version:  pkg.Version,
			Source:   BuiltinSource,
			Provides: provides,
			Entry:    pkg.RelativePath,
			Integrity: market.ExtensionIntegrity{
				SHA256: pkg.SHA256,
			},
			Executable: false,
		})
	}
	return out
}

// skillRootJoin 拼接技能根路径。
//
// **必须用 `filepath.Join` 而不是手写斜杠**：
// 技能根集合是用 `filepath.Join` 生成的，
// Windows 上那是 `\`。手写 `/` 会让两边的字符串
// 永远不相等，于是 skill 能力永远不会被声明。
func skillRootJoin(base, relative string) string {
	return filepath.Join(base, relative)
}

// AllDescriptors 合并部署级与内置描述符。
func AllDescriptors(input BuiltinDescriptorInput) []market.ExtensionDescriptor {
	out := make([]market.ExtensionDescriptor, 0, 16)
	out = append(out, DeploymentDescriptors()...)
	out = append(out, BuiltinDescriptors(input)...)
	return out
}

// DescribeDescriptor 返回描述符的一行摘要。
func DescribeDescriptor(descriptor market.ExtensionDescriptor) string {
	provides := "(none)"
	if len(descriptor.Provides) > 0 {
		provides = strings.Join(descriptor.Provides, "+")
	}
	executable := "declarative"
	if descriptor.Executable {
		executable = "executable"
	}
	return fmt.Sprintf("extension %s@%s from %s provides %s (%s)",
		descriptor.ID, descriptor.Version, descriptor.Source, provides, executable)
}

// ---------- MCP broker 代理 ----------

// broker 代理的常量。对应 plugins/broker_proxy.py。
const (
	// BrokerCallTimeoutSeconds 是工具调用超时。
	//
	// **比发现超时更长**：工具调用可能真的在跑一段命令，
	// 而发现只是查一次清单。
	BrokerCallTimeoutSeconds = 60.0
	// BrokerDiscoverTimeoutSeconds 是工具发现超时。
	BrokerDiscoverTimeoutSeconds = 30.0
	// BrokerDefaultURL 是 broker 的默认地址。
	// BrokerToolsPath 是工具发现接口的路径。
	BrokerToolsPath = "/v1/mcp/tools"
	// BrokerCallPath 是工具调用接口的路径。
	BrokerCallPath = "/v1/mcp/call"
	// BrokerTokenHeader 是内部令牌的请求头名。
	BrokerTokenHeader = backends.FilestoreInternalTokenHeader
	// BrokerNotConfiguredMessage 是缺少令牌的错误。
	BrokerNotConfiguredMessage = "mcp broker not configured (INTERNAL_TOKEN missing)"
)

// BrokerDefaultURL 由 netcfg 的本机端口得到（常量表达式做不到，改 var）。
var BrokerDefaultURL = netcfg.LocalURL(netcfg.BrokerPort)

// BrokerEndpoint 归一 broker 的基地址。
//
// 对应 `_endpoint` 里的处理。**去尾斜杠**：不去的话
// `base + path` 会拼出双斜杠，有些服务端会 404。
func BrokerEndpoint(baseURL string) string {
	address := strings.TrimSpace(baseURL)
	if address == "" {
		address = BrokerDefaultURL
	}
	return strings.TrimRight(address, "/")
}

// ValidateBrokerURL 校验 broker 地址可用。
func ValidateBrokerURL(baseURL string) error {
	resolved := BrokerEndpoint(baseURL)
	parsed, err := url.Parse(resolved)
	if err != nil {
		return fmt.Errorf("mcp broker url is invalid: %w", err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("mcp broker url is incomplete: %q", resolved)
	}
	return nil
}

// BrokerListToolsPayload 构造工具发现载荷。
func BrokerListToolsPayload(userID, serverName string) map[string]any {
	return map[string]any{
		"user_id":     userID,
		"server_name": serverName,
	}
}

// BrokerListToolsResult 提取工具发现的结果。
//
// 对应 `list(data.get("tools") or [])`。**缺失或非数组 → 空**：
// 发现失败当成「没有工具」，不抛异常——上层会把它当成
// 一次空发现继续跑。
func BrokerListToolsResult(payload map[string]any) []map[string]any {
	raw, exists := payload["tools"]
	if !exists || raw == nil {
		return nil
	}
	list, isList := raw.([]any)
	if !isList {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if object, isObject := item.(map[string]any); isObject {
			out = append(out, object)
		}
	}
	return out
}

// BrokerCallInput 是一次工具调用的参数。
type BrokerCallInput struct {
	UserID     string
	ToolName   string
	Args       map[string]any
	ServerName string
	TenantID   int
	SessionID  string
	ToolCallID string
	ToolsMode  string
}

// DefaultBrokerToolsMode 是默认的工具模式。
const DefaultBrokerToolsMode = "auto"

// BrokerCallPayload 构造工具调用载荷。
//
// 对应 `call_tool` 的载荷。**八个字段**，其中 `arguments`
// 在 nil 时给空对象——JSON 里 `null` 与 `{}` 对服务端不同。
func BrokerCallPayload(input BrokerCallInput) map[string]any {
	args := input.Args
	if args == nil {
		args = map[string]any{}
	}
	mode := input.ToolsMode
	if mode == "" {
		mode = DefaultBrokerToolsMode
	}
	return map[string]any{
		"user_id":      input.UserID,
		"tool_name":    input.ToolName,
		"arguments":    args,
		"server_name":  input.ServerName,
		"tenant_id":    input.TenantID,
		"session_id":   input.SessionID,
		"tool_call_id": input.ToolCallID,
		"tools_mode":   mode,
	}
}

// BrokerHTTPError 构造 broker 的 HTTP 错误。
func BrokerHTTPError(status int, detail string) error {
	if detail == "" {
		detail = "-"
	}
	return fmt.Errorf("mcp broker HTTP %d: %s", status, detail)
}
