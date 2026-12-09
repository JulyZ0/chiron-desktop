package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// 配置加载的常量。对应 hooks/config.py:23-32。
const (
	// HookConfigMaxFileBytes 是配置文件的大小上限（1MB）。
	HookConfigMaxFileBytes = 1 << 20
	// HookMaxPerLoad 是单次加载的钩子总数上限。
	//
	// 64：再多的话每次工具调用都要跑几十个钩子，
	// 延迟会压过钩子带来的价值。
	HookMaxPerLoad = 64
	// HookConfigMaxCodeBytes 是代码钩子的字节上限（64KB）。
	HookConfigMaxCodeBytes = 64 << 10
	// HookConfigMaxCommandBytes 是命令钩子的字节上限（64KB）。
	HookConfigMaxCommandBytes = 64 << 10
	// HookConfigMaxURLChars 是 webhook URL 的字符上限。
	HookConfigMaxURLChars = 2048
	// HookConfigMaxMatcherChars 是 matcher 的字符上限。
	HookConfigMaxMatcherChars = 256
	// HookConfigEvent 是配置层面审计的伪事件名。
	HookConfigEvent = "*"
	// HookConfigHook 是配置层面审计的伪钩子名。
	HookConfigHook = "<config>"
)

// HookLoadResult 是一次配置加载的结果。
type HookLoadResult struct {
	Loaded  int
	Skipped int
	Failed  bool
	Reason  string
}

// Dict 转成对外字典。
func (r HookLoadResult) Dict() map[string]any {
	out := map[string]any{
		"loaded":  r.Loaded,
		"skipped": r.Skipped,
		"failed":  r.Failed,
	}
	if r.Reason != "" {
		out["reason"] = r.Reason
	}
	return out
}

// HookConfigAudit 是配置层的审计回调。
//
// 注入而不是直接写文件：让加载逻辑可以被完整测试。
type HookConfigAudit func(outcome, reason string)

// HookConfigSkip 是条目被跳过的回调。
//
// 跳过不是错误：一条坏配置不该让整个文件失效。
type HookConfigSkip func(reason string)

// HookRegistrar 是注册钩子的回调。
//
// 返回是否注册成功。对应 Manager.register 的布尔返回值。
type HookRegistrar func(hook Hook) bool

// RegisterGroup 处理一个事件分组。
//
// 对应 _register_group。返回 (载入数, 跳过数)。
//
// **分组的五道前置检查优先于条目**：
//  1. 条目不是对象
//  2. matcher 超长
//  3. matcher 用在非工具事件
//  4. matcher 正则非法
//  5. hooks 数组缺失或为空
//
// 前置检查失败时整个分组算 1 个跳过（不是按条目数算）——
// 因为根本没能枚举条目。
//
// **遍历中预算耗尽时 break，并把它后面的全部算作跳过**：
// 那些条目确实没被处理，报「跳过」比报「不存在」诚实。
func RegisterGroup(event string, entry any, budget int,
	register HookRegistrar, skip HookConfigSkip) (int, int) {

	object, isObject := entry.(map[string]any)
	if !isObject {
		skip(event + ": entry is not an object")
		return 0, 1
	}

	matcher := textOf(object["matcher"])
	if len([]rune(matcher)) > HookConfigMaxMatcherChars {
		skip(fmt.Sprintf("%s: matcher exceeds %d chars", event, HookConfigMaxMatcherChars))
		return 0, 1
	}
	if matcher != "" && !MatcherApplies(event) {
		skip(event + ": matcher is only valid on tool events")
		return 0, 1
	}
	if matcher != "" {
		if _, err := compileHookMatcher(matcher); err != nil {
			skip(fmt.Sprintf("%s: invalid matcher regex: %v", event, err))
			return 0, 1
		}
	}

	rawItems, exists := object["hooks"]
	if !exists {
		skip(fmt.Sprintf("%s: missing non-empty 'hooks' array", event))
		return 0, 1
	}
	items, isList := rawItems.([]any)
	if !isList || len(items) == 0 {
		skip(fmt.Sprintf("%s: missing non-empty 'hooks' array", event))
		return 0, 1
	}

	loaded := 0
	skipped := 0

	for index, rawItem := range items {
		// **预算耗尽：把剩余全部算作跳过**
		if loaded >= budget {
			skip(fmt.Sprintf("%s: hook budget (%d) reached; remaining entries ignored",
				event, HookMaxPerLoad))
			skipped += len(items) - index
			break
		}

		item, isObject := rawItem.(map[string]any)
		if !isObject {
			skip(fmt.Sprintf("%s[%d]: hook is not an object", event, index))
			skipped++
			continue
		}

		kind := textOf(item["type"])
		if kind == "" {
			kind = HookHandlerPython
		}
		if !isValidHookHandler(kind) {
			skip(fmt.Sprintf("%s[%d]: unsupported handler type %q (supported: %s)",
				event, index, kind, strings.Join(sortedHandlers(), ", ")))
			skipped++
			continue
		}

		// **声明文件不能注册非部署级钩子**
		declaredOwner := textOf(item["owner"])
		if declaredOwner != "" && declaredOwner != HookOwnerDeployment {
			skip(fmt.Sprintf(
				"%s[%d]: declaration files may not register %q hooks",
				event, index, declaredOwner))
			skipped++
			continue
		}

		name := textOf(item["name"])
		if name == "" {
			name = fmt.Sprintf("%s#%d", event, index)
		}

		hook := Hook{
			Event:   event,
			Name:    name,
			Owner:   HookOwnerDeployment,
			Matcher: matcher,
			Handler: kind,
		}
		if matcher != "" {
			compiled, err := compileHookMatcher(matcher)
			if err != nil {
				skip(fmt.Sprintf("%s[%d]: invalid matcher regex: %v", event, index, err))
				skipped++
				continue
			}
			hook.MatcherRe = compiled
		}

		switch kind {
		case HookHandlerCommand:
			command := textOf(item["command"])
			if command == "" {
				skip(fmt.Sprintf("%s[%d]: missing 'command'", event, index))
				skipped++
				continue
			}
			if len([]byte(command)) > HookConfigMaxCommandBytes {
				skip(fmt.Sprintf("%s[%d]: command exceeds %d bytes",
					event, index, HookConfigMaxCommandBytes))
				skipped++
				continue
			}
			hook.Command = command

		case HookHandlerWebhook:
			url := textOf(item["url"])
			if url == "" {
				skip(fmt.Sprintf("%s[%d]: missing 'url'", event, index))
				skipped++
				continue
			}
			if len([]rune(url)) > HookConfigMaxURLChars {
				skip(fmt.Sprintf("%s[%d]: url exceeds %d chars",
					event, index, HookConfigMaxURLChars))
				skipped++
				continue
			}
			hook.URL = url

		default:
			code := textOf(item["code"])
			if code == "" {
				skip(fmt.Sprintf("%s[%d]: missing 'code'", event, index))
				skipped++
				continue
			}
			if len([]byte(code)) > HookConfigMaxCodeBytes {
				skip(fmt.Sprintf("%s[%d]: code exceeds %d bytes",
					event, index, HookConfigMaxCodeBytes))
				skipped++
				continue
			}
			hook.Code = code
		}

		if register(hook) {
			loaded++
		} else {
			skipped++
		}
	}

	return loaded, skipped
}

// LoadHooksConfig 从 JSON 内容加载钩子配置。
//
// 对应 load_hooks_config。传入已读出的字节，
// 文件 I/O 由调用方负责（测试与生产共用这一层）。
//
// **五道整体失败**：
//  1. 超过 1MB
//  2. 不是合法 UTF-8 JSON
//  3. 顶层不是对象
//  4. 缺 "hooks" 对象
//  5. （文件读不到由调用方处理）
//
// 整体失败与条目跳过的区别：前者让整份配置失效，
// 后者保留其余配置。**只有结构性错误才整体失败**。
func LoadHooksConfig(raw []byte, register HookRegistrar,
	skip HookConfigSkip, audit HookConfigAudit) HookLoadResult {

	if len(raw) > HookConfigMaxFileBytes {
		return failHookConfig(fmt.Sprintf("config exceeds %d bytes", HookConfigMaxFileBytes),
			skip, audit, true)
	}

	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return failHookConfig("config is not valid UTF-8 JSON: "+err.Error(),
			skip, audit, true)
	}
	if document == nil {
		return failHookConfig("top level must be an object", skip, audit, true)
	}

	rawGroup, exists := document["hooks"]
	if !exists {
		return failHookConfig("missing 'hooks' object", skip, audit, true)
	}
	group, isObject := rawGroup.(map[string]any)
	if !isObject {
		return failHookConfig("missing 'hooks' object", skip, audit, true)
	}

	loaded := 0
	skipped := 0

	for eventName, rawEntries := range group {
		// **未知事件只跳过，配置整体仍有效**
		if !IsValidHookEvent(eventName) {
			skip(fmt.Sprintf("unknown event %q (ignored, config stays valid)", eventName))
			skipped++
			continue
		}

		entries, isList := rawEntries.([]any)
		if !isList {
			skip(eventName + ": value must be an array")
			skipped++
			continue
		}

		for _, entry := range entries {
			groupLoaded, groupSkipped := RegisterGroup(
				eventName, entry, HookMaxPerLoad-loaded, register, skip)
			loaded += groupLoaded
			skipped += groupSkipped
		}
	}

	if audit != nil {
		audit("config_loaded", fmt.Sprintf("loaded=%d skipped=%d", loaded, skipped))
	}
	return HookLoadResult{Loaded: loaded, Skipped: skipped}
}

// failHookConfig 构造整体失败的结果。
func failHookConfig(reason string, skip HookConfigSkip,
	audit HookConfigAudit, writeAudit bool) HookLoadResult {

	if writeAudit && audit != nil {
		audit("config_failed", reason)
	}
	return HookLoadResult{Failed: true, Reason: reason}
}

// textOf 取字符串值，非字符串返回空。
func textOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// sortedHandlers 返回排序后的处理器名（便于错误消息）。
func sortedHandlers() []string {
	out := make([]string, len(HookHandlers))
	copy(out, HookHandlers)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// compileHookMatcher 编译 matcher 正则。
func compileHookMatcher(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile(pattern)
}

// DescribeHookLoad 返回加载结果的一行描述。
func DescribeHookLoad(result HookLoadResult) string {
	if result.Failed {
		return "hooks config failed: " + result.Reason
	}
	return fmt.Sprintf("hooks config: %d loaded, %d skipped",
		result.Loaded, result.Skipped)
}
