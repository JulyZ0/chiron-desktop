package hooks

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 钩子配置的常量。对应 hooks/config.py:23-31。
const (
	// MaxHookFileBytes 是配置文件的大小上限。
	//
	// **1 MiB**：配置文件里只有钩子的声明（命令、URL、短脚本），
	// 正常不会超过几十 KB。1 MiB 是「肯定不是配置文件」的界线。
	MaxHookFileBytes = 1 << 20
	// MaxHooksPerLoad 是单次加载的钩子上限。
	//
	// **64**：钩子会在每次工具调用时同步执行，数量直接决定
	// 延迟。64 个已经是「每次工具调用多跑 64 个钩子」的量级。
	MaxHooksPerLoad = 64
	// MaxHookCodeBytes 是 Python 钩子代码的字节上限。
	MaxHookCodeBytes = 64 << 10
	// MaxHookCommandBytes 是命令的字节上限。
	MaxHookCommandBytes = 64 << 10
	// MaxHookURLChars 是 webhook URL 的字符上限。
	//
	// **2048**：浏览器地址栏的经典上限。更长的 URL 会被多数
	// 服务端拒绝，而它也可能是某种注入尝试。
	MaxHookURLChars = 2048
	// MaxHookMatcherChars 是 matcher 正则的字符上限。
	MaxHookMatcherChars = 256
	// HookConfigEvent 是配置级审计记录使用的事件名。
	HookConfigEvent = "*"
	// HookConfigName 是配置级审计记录使用的钩子名。
	HookConfigName = "<config>"
)

// 配置加载的判定动作。
const (
	// HookLoadActionRegister 表示该条目可以注册。
	HookLoadActionRegister = "register"
	// HookLoadActionSkip 表示该条目跳过。
	HookLoadActionSkip = "skip"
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
	}
	if r.Failed {
		out["failed"] = true
		out["reason"] = r.Reason
	}
	return out
}

// HookEntryVerdict 是对一个钩子条目的判定。
type HookEntryVerdict struct {
	// Action 是 register 或 skip。
	Action string
	// Reason 是跳过原因（Action 为 register 时为空）。
	Reason string
	// Name 是钩子的最终名字（可能由生成得出）。
	Name string
	// Handler 是处理器类型。
	Handler string
	// Command / URL / Code 按处理器类型择一有值。
	Command string
	URL     string
	Code    string
}

// ValidateHookGroup 校验一个事件条目组的前置条件。
//
// 对应 `_register_group` 开头到 `items` 检查的那一段。**五道**：
//
//  1. entry 必须是对象
//  2. matcher 不超过 256 字符
//  3. **matcher 非空时事件必须支持它**
//  4. matcher 必须是合法正则
//  5. `hooks` 必须是**非空数组**
//
// 返回 `(reason, ok)`；ok 为假表示整组跳过。
//
// 第 2 道在正则编译**之前**：一个超长的正则即使语法合法，编译
// 也可能耗时很久（正则编译是 O(pattern 长度) 甚至更多）。
//
// 第 5 道的「非空」：`"hooks": []` 是常见的占位写法，静默跳过
// 就好，不该报错。
func ValidateHookGroup(event string, entry map[string]any,
	matcher string, hookCount int) (string, bool) {

	if entry == nil {
		return event + ": entry is not an object", false
	}
	if len([]rune(matcher)) > MaxHookMatcherChars {
		return fmt.Sprintf("%s: matcher exceeds %d chars", event, MaxHookMatcherChars), false
	}
	if matcher != "" && !MatcherApplies(event) {
		return event + ": matcher is only valid on tool events", false
	}
	if matcher != "" {
		if reason := validateHookMatcher(matcher); reason != "" {
			return event + ": " + reason, false
		}
	}
	if hookCount <= 0 {
		return event + ": missing non-empty 'hooks' array", false
	}
	return "", true
}

// validateHookMatcher 校验正则语法，返回空串表示合法。
func validateHookMatcher(matcher string) string {
	if _, err := regexp.Compile(matcher); err != nil {
		return "invalid matcher regex: " + err.Error()
	}
	return ""
}

// HookBudgetState 是一次加载的预算状态。
type HookBudgetState struct {
	Loaded int
}

// ShouldStopForBudget 判断是否因预算耗尽而停止。
//
// 对应 `if loaded >= budget`。**按已注册数算，不是按条目数**：
// 被跳过的条目不该占用预算，否则一个坏配置会把后面所有好钩子
// 都挤掉。
func (s HookBudgetState) ShouldStopForBudget() bool {
	return s.Loaded >= MaxHooksPerLoad
}

// RemainingBudget 返回剩余预算。
func (s HookBudgetState) RemainingBudget() int {
	remaining := MaxHooksPerLoad - s.Loaded
	if remaining < 0 {
		return 0
	}
	return remaining
}

// ValidateHookEntry 校验一个具体的钩子条目。
//
// 对应 `_register_group` 的循环体。**七道，顺序即代价**：
//
//  1. 条目必须是对象
//  2. `type` 缺省 `python`，必须在三种之内
//  3. **`owner` 声明只能是 `deployment`**
//  4. 名字缺省为 `{event}#{index}`
//  5. command 类型：必须有 command，且不超过 64 KiB
//  6. webhook 类型：必须有 url，且不超过 2048 字符
//  7. python 类型：必须有 code，且不超过 64 KiB
//
// 第 3 道是配置加载独有的：**声明文件不能注册非 deployment
// 钩子**。少了它，一份配置文件就能冒充用户钩子，绕过
// `hooks_allow_user_defined` 开关。
//
// 第 4 道的默认名让审计日志有东西可写——匿名钩子出问题时
// 无从定位。
//
// 三种 handler 的长度判据不同：command 与 code 按**字节**
// （它们会进 argv 或代码解析器），url 按**字符**（它是给人看
// 与网络层用）。
func ValidateHookEntry(event string, index int, item map[string]any) HookEntryVerdict {
	skip := func(reason string) HookEntryVerdict {
		return HookEntryVerdict{
			Action: HookLoadActionSkip,
			Reason: fmt.Sprintf("%s[%d]: %s", event, index, reason),
		}
	}

	// 1. **必须是对象**
	if item == nil {
		return skip("hook is not an object")
	}

	// 2. **type 缺省 python**
	kind := configText(item["type"])
	if kind == "" {
		kind = HookHandlerPython
	}
	if _, supported := HookHandlers[kind]; !supported {
		supportedList := make([]string, 0, len(HookHandlers))
		for name := range HookHandlers {
			supportedList = append(supportedList, name)
		}
		sort.Strings(supportedList)
		return skip(fmt.Sprintf("unsupported handler type %q (supported: %s)",
			kind, strings.Join(supportedList, ", ")))
	}

	// 3. **声明文件只能注册 deployment 钩子**
	declaredOwner := configText(item["owner"])
	if declaredOwner != "" && declaredOwner != HookOwnerDeployment {
		return skip(fmt.Sprintf(
			"declaration files may not register %q hooks", declaredOwner))
	}

	// 4. **名字缺省生成**
	name := configText(item["name"])
	if name == "" {
		name = fmt.Sprintf("%s#%d", event, index)
	}

	verdict := HookEntryVerdict{
		Action:  HookLoadActionRegister,
		Name:    name,
		Handler: kind,
	}

	switch kind {
	case HookHandlerCommand:
		// 5. **command 按字节**
		command := configText(item["command"])
		if command == "" {
			return skip("missing 'command'")
		}
		if len(command) > MaxHookCommandBytes {
			return skip(fmt.Sprintf("command exceeds %d bytes", MaxHookCommandBytes))
		}
		verdict.Command = command
	case HookHandlerWebhook:
		// 6. **url 按字符**
		rawURL := configText(item["url"])
		if rawURL == "" {
			return skip("missing 'url'")
		}
		if len([]rune(rawURL)) > MaxHookURLChars {
			return skip(fmt.Sprintf("url exceeds %d chars", MaxHookURLChars))
		}
		verdict.URL = rawURL
	default:
		// 7. **code 按字节**
		code := configText(item["code"])
		if code == "" {
			return skip("missing 'code'")
		}
		if len(code) > MaxHookCodeBytes {
			return skip(fmt.Sprintf("code exceeds %d bytes", MaxHookCodeBytes))
		}
		verdict.Code = code
	}

	return verdict
}

// configText 把配置值读成字符串。
//
// 对应 `_text`：**非字符串一律当空**。不做 `fmt.Sprint` 是因为
// 一个数字型的 `"command": 42` 说明配置写错了，字符串化成
// `"42"` 会让它去执行一个叫 42 的命令。
func configText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// ValidateHookDocument 校验配置文档的顶层结构。
//
// 对应 `load_hooks_config` 的前置检查。**四道**：
//
//	文件可读（由调用方负责）
//	大小不超过 1 MiB
//	顶层是对象
//	**必须有 `hooks` 对象**
//
// 「必须有 `hooks` 对象」是硬性要求而不是跳过：一份没有
// 这个字段的文件**不是钩子配置文件**，静默接受它会让用户
// 以为自己的配置生效了。
func ValidateHookDocument(document any) (map[string]any, string) {
	dict, ok := document.(map[string]any)
	if !ok {
		return nil, "top level must be an object"
	}
	group, ok := dict["hooks"].(map[string]any)
	if !ok {
		return nil, "missing 'hooks' object"
	}
	return group, ""
}

// ValidateHookEventGroup 校验一个事件名下的一组条目。
//
// 对应 `load_hooks_config` 的循环体前半。**两条**：
//
//  1. 事件名必须已知——**未知事件是 skip 不是 fail**，
//     `(ignored, config stays valid)`
//  2. 值必须是数组
//
// 第 1 条的宽容很重要：一份给新版本写的配置在旧版本上仍能加载
// 其余部分。反过来，把未知事件当致命错误会让版本升级/回滚变成
// 「钩子系统整个不工作」。
func ValidateHookEventGroup(eventName string, entries any) ([]any, string, bool) {
	if !IsKnownHookEvent(eventName) {
		return nil, fmt.Sprintf("unknown event %q (ignored, config stays valid)", eventName),
			false
	}
	list, ok := entries.([]any)
	if !ok {
		return nil, eventName + ": value must be an array", false
	}
	return list, "", true
}

// PlanHookGroupLoad 规划一个条目组的加载结果。
//
// 把「预算递减」与「逐条校验」组合起来。**预算耗尽时剩余条目
// 全部计为跳过**（`skipped += len(items) - index`），而不是
// 逐条遍历——它们的结果已经确定。
func PlanHookGroupLoad(event string, items []map[string]any,
	state HookBudgetState) ([]HookEntryVerdict, int, int) {

	verdicts := make([]HookEntryVerdict, 0, len(items))
	loaded := 0
	skipped := 0

	for index, item := range items {
		// **预算耗尽 → 剩余全部跳过**
		if state.Loaded+loaded >= MaxHooksPerLoad {
			skipped += len(items) - index
			break
		}
		verdict := ValidateHookEntry(event, index, item)
		if verdict.Action == HookLoadActionRegister {
			loaded++
			verdicts = append(verdicts, verdict)
			continue
		}
		skipped++
	}
	return verdicts, loaded, skipped
}

// ---------- 描述 ----------

// DescribeHookLoadResult 返回加载结果的一行描述。
func DescribeHookLoadResult(result HookLoadResult) string {
	if result.Failed {
		return "hooks config: failed (" + result.Reason + ")"
	}
	return fmt.Sprintf("hooks config: %d loaded, %d skipped",
		result.Loaded, result.Skipped)
}

// DescribeHookEntryVerdict 返回条目判定的一行描述。
//
// **不含命令与 URL 内容**：它们可能带凭据。只报类型与名字。
func DescribeHookEntryVerdict(verdict HookEntryVerdict) string {
	if verdict.Action == HookLoadActionSkip {
		return "hook entry: skipped (" + verdict.Reason + ")"
	}
	return fmt.Sprintf("hook entry: %q via %s", verdict.Name, verdict.Handler)
}
