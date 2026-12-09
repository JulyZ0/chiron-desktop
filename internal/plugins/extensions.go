// Package plugins 实现部署级扩展装载与租户能力解析。
//
// 对应 python-engine/app/plugins/extensions.py。
package plugins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/backends"
	"github.com/JulyZ0/chiron-desktop/internal/market"
)

// 扩展装载的常量。对应 plugins/extensions.py:31-36。
const (
	// OwnerDeployment 表示部署级归属。
	OwnerDeployment = "deployment"
	// OwnerTenant 表示租户级归属。
	OwnerTenant = "tenant"
	// SourceDeployment 是部署级来源标记。
	SourceDeployment = market.SourceDeployment
	// ManifestName 是部署清单的文件名。
	ManifestName = "extensions.json"
)

// NoRegistrationPoint 是「引擎认得但部署级清单没有登记点」的能力。
//
// 这些能力需要引擎内部挂载点，而 `extensions.json` 只接了
// tool 与 route 两种。声明它们会被明确拒绝而不是静默忽略。
var NoRegistrationPoint = map[string]struct{}{
	"provider":    {},
	"interceptor": {},
	"theme":       {},
}

// 扩展装载的错误消息。
const (
	// ExtensionEscapesRootTemplate 是路径逃逸的消息。
	ExtensionEscapesRootTemplate = "path %q escapes the deployment directory"
	// ExtensionNotFileTemplate 是「不是可读文件」的消息。
	ExtensionNotFileTemplate = "path %q is not a readable file in the deployment directory"
	// ExtensionInvalidRefTemplate 是模块引用格式错误的消息。
	ExtensionInvalidRefTemplate = "invalid module reference %v (expected 'relative/path.py:attr')"
	// ExtensionAttrNotFoundTemplate 是属性缺失的消息。
	ExtensionAttrNotFoundTemplate = "attribute %q not found in %q"
	// ExtensionNotCallableTemplate 是「不是可调用对象」的消息。
	ExtensionNotCallableTemplate = "%v does not resolve to a callable"
	// ExtensionModuleImportTemplate 是模块导入失败的消息。
	ExtensionModuleImportTemplate = "module %q failed to import: %v"
)

// ExtensionError 是部署扩展的错误。
type ExtensionError struct {
	Message string
}

// Error 实现 error。
func (e *ExtensionError) Error() string { return e.Message }

// UnsupportedProvideError 是能力不支持的错误。
type UnsupportedProvideError struct {
	ExtensionError
}

// TenantExtensionError 是租户配置的错误。
type TenantExtensionError struct {
	Message string
}

// Error 实现 error。
func (e *TenantExtensionError) Error() string { return e.Message }

// NewExtensionError 构造扩展错误。
func NewExtensionError(format string, args ...any) *ExtensionError {
	return &ExtensionError{Message: fmt.Sprintf(format, args...)}
}

// LoadReport 是一次部署扩展装载的报告。
type LoadReport struct {
	LoadedTools  []string
	LoadedRoutes []string
	Errors       []string
	Descriptors  []market.ExtensionDescriptor
}

// OK 判断是否没有错误。
//
// 对应 `ok`。**只看 Errors**：加载到 0 个扩展也算成功——
// 那是合法的部署（清单里什么都没声明）。
func (r *LoadReport) OK() bool { return len(r.Errors) == 0 }

// AddError 记录一条错误。
func (r *LoadReport) AddError(format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
}

// ---------- 路由登记 ----------

// DeploymentExtensions 是部署级后端路由的登记处。
type DeploymentExtensions struct {
	routes map[string]backends.Backend
}

// NewDeploymentExtensions 返回一个空的登记处。
func NewDeploymentExtensions() *DeploymentExtensions {
	return &DeploymentExtensions{routes: map[string]backends.Backend{}}
}

// RegisterBackendRoute 登记一条挂载点路由。
func (d *DeploymentExtensions) RegisterBackendRoute(mount string, backend backends.Backend) {
	if d.routes == nil {
		d.routes = map[string]backends.Backend{}
	}
	d.routes[backends.NormalizeMount(mount)] = backend
}

// Routes 返回路由的副本。
//
// **返回副本而不是内部 map**：调用方不该能改到登记处的状态。
func (d *DeploymentExtensions) Routes() map[string]backends.Backend {
	out := make(map[string]backends.Backend, len(d.routes))
	for mount, backend := range d.routes {
		out[mount] = backend
	}
	return out
}

// BuildBackend 构造组合后端。
func (d *DeploymentExtensions) BuildBackend(fallback backends.Backend) *backends.CompositeBackend {
	return backends.NewCompositeBackend(fallback, d.Routes())
}

// ---------- 路径与引用解析 ----------

// ResolveWithinRoot 解析部署目录内的相对路径。
//
// 对应 _resolve_within_root。**两道检查**：
//
//  1. 解析后必须在根之内（防 `../` 逃逸与符号链接逃逸）
//  2. 必须是**存在的文件**
//
// 用解析后的真实路径判断而不是字符串前缀：符号链接可以指向
// 目录外面，字符串比较看不出来。
func ResolveWithinRoot(root, relative string) (string, error) {
	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return "", NewExtensionError("%s", err.Error())
	}
	if realRoot, evalErr := filepath.EvalSymlinks(resolvedRoot); evalErr == nil {
		resolvedRoot = realRoot
	}

	candidate, err := filepath.Abs(filepath.Join(resolvedRoot, relative))
	if err != nil {
		return "", NewExtensionError("%s", err.Error())
	}
	if realCandidate, evalErr := filepath.EvalSymlinks(candidate); evalErr == nil {
		candidate = realCandidate
	}

	if !WithinPath(resolvedRoot, candidate) {
		return "", NewExtensionError(ExtensionEscapesRootTemplate, relative)
	}

	info, statErr := os.Stat(candidate)
	if statErr != nil || info.IsDir() {
		return "", NewExtensionError(ExtensionNotFileTemplate, relative)
	}
	return candidate, nil
}

// WithinPath 判断 target 是否在 root 之内（含相等）。
//
// 对应路径包含判断。**空根或空路径一律 false**：
// 没有根就没有「之内」这个概念，返回 true 会让任意路径
// 都变成「在工作区内」，那是逃逸检查的反面。
//
// 比较用**折叠后的前缀 + 分隔符**，避免 `/a/b` 匹配 `/a/bc`。
func WithinPath(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	foldedRoot := strings.ToLower(filepath.Clean(root))
	foldedTarget := strings.ToLower(filepath.Clean(target))
	if foldedRoot == foldedTarget {
		return true
	}
	trimmed := strings.TrimRight(foldedRoot, string(filepath.Separator))
	return strings.HasPrefix(foldedTarget, trimmed+string(filepath.Separator))
}

// SplitModuleReference 拆分 `relative/path.py:attr` 引用。
//
// **按最后一个冒号拆**：Windows 路径含 `C:`，按第一个冒号拆
// 会把盘符当成属性名。
func SplitModuleReference(spec string) (string, string, error) {
	index := strings.LastIndex(spec, ":")
	if index < 0 {
		return "", "", NewExtensionError(ExtensionInvalidRefTemplate, spec)
	}
	return spec[:index], spec[index+1:], nil
}

// AttributeResolver 解析模块属性。
//
// 参数是 (相对路径, 属性名)，返回属性值。
// 注入而不是内嵌模块装载：让引用解析逻辑可以被测试。
type AttributeResolver func(relative, attribute string) (any, error)

// ResolveAttribute 解析并校验一个可调用属性。
//
// 对应 _resolve_attr。**三道校验**：引用格式、属性存在、**可调用**。
//
// 最后一条要有：把一个非函数值当 handler 注册，失败会发生在
// 真正调用时，而不是装载时——那时候现场已经离原因很远。
func ResolveAttribute(root, spec string, resolver AttributeResolver) (any, error) {
	relative, attribute, err := SplitModuleReference(spec)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(relative) == "" || strings.TrimSpace(attribute) == "" {
		return nil, NewExtensionError(ExtensionInvalidRefTemplate, spec)
	}

	if _, pathErr := ResolveWithinRoot(root, relative); pathErr != nil {
		return nil, pathErr
	}

	if resolver == nil {
		return nil, NewExtensionError("no attribute resolver configured")
	}
	value, resolveErr := resolver(relative, attribute)
	if resolveErr != nil {
		return nil, NewExtensionError(ExtensionAttrNotFoundTemplate, attribute, relative)
	}
	if !IsCallable(value) {
		return nil, NewExtensionError(ExtensionNotCallableTemplate, spec)
	}
	return value, nil
}

// IsCallable 判断值是否可调用。
//
// 对应 `callable(obj)`。Go 里对应函数类型。
func IsCallable(value any) bool {
	if value == nil {
		return false
	}
	return reflect.ValueOf(value).Kind() == reflect.Func
}

// ---------- 清单校验 ----------

// CheckManifestProvides 校验清单的 `provides` 声明。
//
// 对应 _check_manifest_provides。**这段是整份文件里最值钱的逻辑**：
//
// 部署清单声明 `provides` 是运维在说「我预期这个能力被接入」。
// 引擎如果静默忽略，运维会以为部署成功，直到某天发现功能没生效。
//
// 所以不支持的能力**必须报错并解释为什么**，而且诊断要分三路：
//
//  1. 该能力**尚无登记点** → 列出引擎实际接了哪些
//  2. 引擎**认得**该能力但部署级没有登记点 → 说明该由内置包声明
//  3. **未知能力名** → 列出已知能力
//
// 三路分开是因为运维要采取的动作完全不同。
func CheckManifestProvides(data map[string]any, manifest string) error {
	declared, exists := data["provides"]
	if !exists || declared == nil {
		return nil
	}

	list, isList := declared.([]any)
	if !isList {
		return &UnsupportedProvideError{ExtensionError{Message: fmt.Sprintf(
			"deployment manifest %s: 'provides' must be a list of capability names, "+
				"got %T", manifest, declared)}}
	}

	for _, raw := range list {
		text, isString := raw.(string)
		if !isString || strings.TrimSpace(text) == "" {
			return &UnsupportedProvideError{ExtensionError{Message: fmt.Sprintf(
				"deployment manifest %s: 'provides' contains a non-string or empty "+
					"entry: %v", manifest, raw)}}
		}

		capability := strings.TrimSpace(text)
		if ContainsString(market.ExecutableProvides, capability) {
			continue
		}

		var why string
		if _, noPoint := NoRegistrationPoint[capability]; noPoint {
			why = fmt.Sprintf(
				"该能力尚无登记点（引擎在部署级清单里只接了 %v）",
				market.ExecutableProvides)
		} else if ContainsString(market.KnownProvides, capability) {
			why = fmt.Sprintf(
				"引擎认得该能力，但部署级清单没有它的登记点（这类能力由内置包声明，"+
					"不走 %s；此处只能接 %v）", ManifestName, market.ExecutableProvides)
		} else {
			why = fmt.Sprintf("未知能力名（引擎已知能力：%v）", market.KnownProvides)
		}

		return &UnsupportedProvideError{ExtensionError{Message: fmt.Sprintf(
			"deployment manifest %s: provides %q is not supported by the engine — %s；"+
				"声明了就说明预期它被接入，静默忽略会让你以为部署成功",
			manifest, capability, why)}}
	}
	return nil
}

// ContainsString 判断切片是否含某值。
func ContainsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// ---------- 装载 ----------

// ToolRegistrar 是工具登记的注入点。
type ToolRegistrar interface {
	Register(name, description string, parameters map[string]any, handler any, source string)
}

// LoadTools 装载清单里的工具条目。
//
// 对应 _load_tools。**三种单条失败**：条目不是对象、缺名字、
// 引用解析失败。每条都是**记录错误后继续**——一个坏条目
// 不该让整份清单白费。
//
// 默认值：description 空串，parameters `{"type":"object"}`。
// parameters 的默认值很关键：没有它的工具无法被模型正确调用。
func LoadTools(entries []any, root string, registrar ToolRegistrar,
	report *LoadReport, resolver AttributeResolver) {

	for _, item := range entries {
		object, isObject := item.(map[string]any)
		if !isObject {
			report.AddError("tool entry is not an object: %v", item)
			continue
		}

		name, hasName := object["name"].(string)
		if !hasName || strings.TrimSpace(name) == "" {
			report.AddError("tool entry missing a non-empty 'name'")
			continue
		}

		handlerSpec, _ := object["handler"].(string)
		handler, err := ResolveAttribute(root, handlerSpec, resolver)
		if err != nil {
			report.AddError("tool %q: %v", name, err)
			continue
		}

		description := ""
		if raw, ok := object["description"].(string); ok {
			description = raw
		}

		parameters := map[string]any{"type": "object"}
		if raw, ok := object["parameters"].(map[string]any); ok {
			parameters = raw
		}

		if registrar != nil {
			registrar.Register(name, description, parameters, handler, SourceDeployment)
		}
		report.LoadedTools = append(report.LoadedTools, name)
		report.Descriptors = append(report.Descriptors, market.ExtensionDescriptor{
			ID:       name,
			Version:  "",
			Source:   SourceDeployment,
			Provides: []string{market.ProvideTool},
			Entry:    handlerSpec,
		})
	}
}

// BackendFactory 构造一个后端实例。
type BackendFactory func() backends.Backend

// LoadBackendRoutes 装载清单里的后端路由条目。
//
// 对应 _load_backend_routes。**四种单条失败**：不是对象、
// 缺 mount、工厂解析失败、**工厂返回 nil**。
//
// 最后一条要有：工厂返回 nil 时如果照常登记，后续所有请求
// 都会打到 nil 后端——那是一个更靠后、更难诊断的失败。
func LoadBackendRoutes(entries []any, root string, extensions *DeploymentExtensions,
	report *LoadReport, resolver AttributeResolver, factoryOf func(any) BackendFactory) {

	for _, item := range entries {
		object, isObject := item.(map[string]any)
		if !isObject {
			report.AddError("backend route entry is not an object: %v", item)
			continue
		}

		mount, hasMount := object["mount"].(string)
		if !hasMount || strings.TrimSpace(mount) == "" {
			report.AddError("backend route entry missing a non-empty 'mount'")
			continue
		}

		factorySpec, _ := object["factory"].(string)
		resolved, err := ResolveAttribute(root, factorySpec, resolver)
		if err != nil {
			report.AddError("backend route %q: %v", mount, err)
			continue
		}

		var factory BackendFactory
		if factoryOf != nil {
			factory = factoryOf(resolved)
		}
		if factory == nil {
			report.AddError("backend route %q: factory is not usable", mount)
			continue
		}

		backend := factory()
		if backend == nil {
			report.AddError("backend route %q: factory returned nil", mount)
			continue
		}

		extensions.RegisterBackendRoute(mount, backend)
		normalized := backends.NormalizeMount(mount)
		report.LoadedRoutes = append(report.LoadedRoutes, normalized)
		report.Descriptors = append(report.Descriptors, market.ExtensionDescriptor{
			ID:       normalized,
			Version:  "",
			Source:   SourceDeployment,
			Provides: []string{market.ProvideRoute},
			Entry:    factorySpec,
		})
	}
}

// LoadOptions 是装载的注入参数。
type LoadOptions struct {
	Registrar    ToolRegistrar
	Extensions   *DeploymentExtensions
	Resolver     AttributeResolver
	FactoryOf    func(any) BackendFactory
	ManifestName string
}

// LoadDeploymentExtensions 装载一个部署目录的扩展。
//
// 对应 load_deployment_extensions。**四种整体失败**：
//
//  1. 清单读不了 / 不是合法 JSON
//  2. 清单不是对象
//  3. **`provides` 校验失败 → 直接返回，不装载任何条目**
//  4. （条目级失败只记录，继续）
//
// 第 3 条是整体失败而不是记录：声明了不支持的能力说明
// 这份清单的意图与引擎能力不匹配，继续装载只会产生
// 一半生效的状态。
func LoadDeploymentExtensions(root string, options LoadOptions) *LoadReport {
	report := &LoadReport{}

	manifestName := options.ManifestName
	if manifestName == "" {
		manifestName = ManifestName
	}

	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		report.AddError("cannot read deployment manifest %s: %v", root, err)
		return report
	}
	manifest := filepath.Join(resolvedRoot, manifestName)

	data, readErr := os.ReadFile(manifest)
	if readErr != nil {
		report.AddError("cannot read deployment manifest %s: %v", manifest, readErr)
		return report
	}

	var parsed any
	if jsonErr := json.Unmarshal(data, &parsed); jsonErr != nil {
		report.AddError("cannot read deployment manifest %s: %v", manifest, jsonErr)
		return report
	}

	object, isObject := parsed.(map[string]any)
	if !isObject {
		report.AddError("deployment manifest %s must be a JSON object", manifest)
		return report
	}

	if providesErr := CheckManifestProvides(object, manifest); providesErr != nil {
		report.AddError("%s", providesErr.Error())
		return report
	}

	extensions := options.Extensions
	if extensions == nil {
		extensions = NewDeploymentExtensions()
	}

	LoadTools(asAnySlice(object["tools"]), resolvedRoot, options.Registrar, report, options.Resolver)
	LoadBackendRoutes(asAnySlice(object["backends"]), resolvedRoot, extensions,
		report, options.Resolver, options.FactoryOf)

	return report
}

// asAnySlice 把值转成 []any（非列表返回 nil）。
func asAnySlice(value any) []any {
	if list, ok := value.([]any); ok {
		return list
	}
	return nil
}

// ---------- 租户能力 ----------

// TenantCapabilities 是一个租户的能力声明。
//
// 对应 TenantCapabilities。**全部是数据**：没有 handler、
// 没有可调用对象。租户配置是纯声明式的。
type TenantCapabilities struct {
	EnabledTools    []string
	PromptFragments []string
	BackendRoutes   map[string]string
	MCPServers      []string
}

// RejectExecutables 递归拒绝可执行值。
//
// 对应 _reject_executables。**这是租户级的安全边界**：
//
// 租户配置必须是纯数据。允许可调用对象等于允许租户往引擎里
// 注入任意代码——而租户配置的来源通常比部署配置宽松得多。
//
// 递归遍历映射的**键与值**、以及序列的每个元素：
// 藏在一层嵌套里的函数同样是函数。
func RejectExecutables(value any) error {
	if IsCallable(value) {
		return &TenantExtensionError{Message: "tenant extensions must be declarative data; " +
			"executable/callable values are not allowed " +
			"(use an MCP server or a plugin sandbox instead)"}
	}

	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if err := RejectExecutables(key); err != nil {
				return err
			}
			if err := RejectExecutables(item); err != nil {
				return err
			}
		}
	case map[any]any:
		for key, item := range typed {
			if err := RejectExecutables(key); err != nil {
				return err
			}
			if err := RejectExecutables(item); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range typed {
			if err := RejectExecutables(item); err != nil {
				return err
			}
		}
	case []string:
		for _, item := range typed {
			if err := RejectExecutables(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// StringList 把值转成去空白的字符串列表。
//
// 对应 `_string_list`。**非列表返回空**（不报错）：
// 配置项写错类型时按「没有」处理，而不是让整份配置失效。
func StringList(value any) []string {
	list, ok := value.([]any)
	if !ok {
		if strings, isStrings := value.([]string); isStrings {
			list = make([]any, len(strings))
			for i, s := range strings {
				list[i] = s
			}
		} else {
			return nil
		}
	}

	out := make([]string, 0, len(list))
	for _, item := range list {
		text, isString := item.(string)
		if !isString {
			continue
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

// StringMap 把值转成去空白的字符串映射。
//
// 对应 `_string_map`。**键与值都必须是非空字符串**：
// 键为空会产生一个无法引用的条目；值为空会产生一个
// 看起来存在但实际无效的路由。
func StringMap(value any) map[string]string {
	out := map[string]string{}

	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			trimmedKey := strings.TrimSpace(key)
			if trimmedKey == "" {
				continue
			}
			text, isString := item.(string)
			if !isString {
				continue
			}
			out[trimmedKey] = strings.TrimSpace(text)
		}
	case map[string]string:
		for key, item := range typed {
			trimmedKey := strings.TrimSpace(key)
			if trimmedKey == "" {
				continue
			}
			out[trimmedKey] = strings.TrimSpace(item)
		}
	}
	return out
}

// InterpretTenantConfig 解析租户配置。
//
// 对应 interpret_tenant_config。**顺序很重要**：
//
//  1. 空配置 → 空能力
//  2. **先拒绝可执行值**
//  3. 再解析各字段
//
// 第 2 步必须先做：如果先解析再检查，一份含函数的配置
// 可能已经有一部分被当成有效数据接受了。
//
// `knownTools` 非 nil 时过滤工具名——只允许引擎真的有的工具，
// 否则租户会拿到一个「已启用但不存在」的工具。
func InterpretTenantConfig(config map[string]any, knownTools []string) (TenantCapabilities, error) {
	if len(config) == 0 {
		return TenantCapabilities{}, nil
	}

	if err := RejectExecutables(config); err != nil {
		return TenantCapabilities{}, err
	}

	tools := StringList(config["enabled_tools"])
	if knownTools != nil {
		known := make(map[string]struct{}, len(knownTools))
		for _, name := range knownTools {
			known[name] = struct{}{}
		}
		filtered := make([]string, 0, len(tools))
		for _, name := range tools {
			if _, exists := known[name]; exists {
				filtered = append(filtered, name)
			}
		}
		tools = filtered
	}

	return TenantCapabilities{
		EnabledTools:    tools,
		PromptFragments: StringList(config["prompt_fragments"]),
		BackendRoutes:   StringMap(config["backend_routes"]),
		MCPServers:      StringList(config["mcp_servers"]),
	}, nil
}

// TenantExtensions 是租户级扩展的入口。
type TenantExtensions struct{}

// RegisterTool 拒绝登记可执行代码。
//
// 对应 `register_tool`。**总是拒绝**：租户级没有登记点。
//
// 这个方法存在本身就是文档：调用方会试着调它，
// 而那正是要明确告诉它「租户级只能声明、不能注入」的时刻。
func (TenantExtensions) RegisterTool(name string) error {
	return &TenantExtensionError{Message: fmt.Sprintf(
		"tenant %q cannot register executable code: tenant-level extensions "+
			"are declarative only (use an MCP server or the plugin sandbox instead)", name)}
}

// Interpret 解析租户配置。
func (TenantExtensions) Interpret(config map[string]any, knownTools []string) (
	TenantCapabilities, error) {
	return InterpretTenantConfig(config, knownTools)
}

// DescribeLoadReport 返回装载报告的一行描述。
func DescribeLoadReport(report *LoadReport) string {
	if report == nil {
		return "deployment extensions: no report"
	}
	status := "ok"
	if !report.OK() {
		status = fmt.Sprintf("%d error(s)", len(report.Errors))
	}
	return fmt.Sprintf("deployment extensions: %s, %d tool(s), %d route(s)",
		status, len(report.LoadedTools), len(report.LoadedRoutes))
}

// DescribeTenantCapabilities 返回租户能力的一行描述。
func DescribeTenantCapabilities(capabilities TenantCapabilities) string {
	parts := make([]string, 0, 4)
	if len(capabilities.EnabledTools) > 0 {
		tools := append([]string(nil), capabilities.EnabledTools...)
		sort.Strings(tools)
		parts = append(parts, fmt.Sprintf("tools [%s]", strings.Join(tools, ", ")))
	}
	if len(capabilities.PromptFragments) > 0 {
		parts = append(parts, fmt.Sprintf("%d prompt fragment(s)",
			len(capabilities.PromptFragments)))
	}
	if len(capabilities.BackendRoutes) > 0 {
		routes := make([]string, 0, len(capabilities.BackendRoutes))
		for mount := range capabilities.BackendRoutes {
			routes = append(routes, mount)
		}
		sort.Strings(routes)
		parts = append(parts, fmt.Sprintf("routes [%s]", strings.Join(routes, ", ")))
	}
	if len(capabilities.MCPServers) > 0 {
		parts = append(parts, fmt.Sprintf("%d mcp server(s)", len(capabilities.MCPServers)))
	}
	if len(parts) == 0 {
		return "tenant capabilities: (none)"
	}
	return "tenant capabilities: " + strings.Join(parts, ", ")
}
