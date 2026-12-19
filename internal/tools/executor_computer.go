package tools

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
)

// 桌面工具的动作白名单。动作名直接对应 cua-driver 的 MCP 工具名：
// 中间不做改名，调试时模型看到的错误和驱动日志能对得上。
var (
	computerReadActions = map[string]bool{
		"list_apps":           true,
		"list_windows":        true,
		"get_window_state":    true,
		"get_cursor_position": true,
	}
	computerActActions = map[string]bool{
		"launch_app":  true,
		"click":       true,
		"right_click": true,
		"set_value":   true,
		"type_text":   true,
		"press_key":   true,
		"hotkey":      true,
		"scroll":      true,
		"drag":        true,
		"move_cursor": true,
	}
)

// ComputerFailure 是桌面工具的结构化失败。
//
// 上层按 status/refusal 分支，永远不匹配 message 文案：
//   - unavailable：没有驱动或驱动不可执行
//   - refused：动作不在白名单 / 缺少参数
//   - failed：驱动已启动但操作失败
func ComputerFailure(status, refusal, hint, message string) map[string]any {
	return map[string]any{
		"status":  status,
		"refusal": refusal,
		"hint":    hint,
		"message": message,
	}
}

func (e *Executor) cuaDriver() *CuaDriver {
	e.cuaMu.Lock()
	defer e.cuaMu.Unlock()
	if e.cua == nil {
		e.cua = NewCuaDriver(CuaDriverOptions{})
	}
	return e.cua
}

func (e *Executor) computerRead(args map[string]any) (map[string]any, error) {
	return e.callComputer("computer_read", args, computerReadActions)
}

func (e *Executor) computerAct(args map[string]any) (map[string]any, error) {
	return e.callComputer("computer_act", args, computerActActions)
}

func (e *Executor) callComputer(tool string, args map[string]any, allowed map[string]bool) (map[string]any, error) {
	action := strings.TrimSpace(stringArg(args, "action", ""))
	if action == "" {
		return ComputerFailure("refused", "computer.action_required",
			"action 参数必填", "缺少 action"), nil
	}
	if !allowed[action] {
		return ComputerFailure("refused", "computer.action_unsupported",
			"允许的动作："+strings.Join(sortedActionNames(allowed), ", "),
			"不支持的动作："+action), nil
	}
	driver := e.cuaDriver()
	if !driver.Available() {
		return ComputerFailure("unavailable", "computer.driver_missing",
			"把 cua-driver.exe 放到 resources/bin，或设置 CHIRON_CUA_DRIVER",
			"未找到 cua-driver"), nil
	}
	params := make(map[string]any, len(args))
	for key, value := range args {
		if key == "action" || value == nil {
			continue
		}
		params[key] = value
	}

	// 参数名按驱动声明的 inputSchema 对齐。
	//
	// 现场：模型传 `window` / `app` 都被驱动以 `unknown argument` 拒绝——我们的
	// catalog 用的是面向模型的名字，驱动用的是它自己的名字。两边版本错开时，
	// 靠猜名字没有意义，得按 `tools/list` 里声明的属性来对。
	accepted := driver.InputSchema(context.Background(), action)
	params, dropped := alignComputerParams(accepted, params)
	if len(dropped) > 0 && len(params) == 0 {
		return ComputerFailure("refused", "computer.argument_unsupported",
			"驱动接受的参数："+sortedNames(accepted),
			"驱动不认识这些参数："+strings.Join(dropped, ", ")), nil
	}

	result, err := driver.Call(context.Background(), action, params)
	if err != nil {
		return ComputerFailure("failed", "computer.driver_failed",
			"检查 cua-driver 版本与桌面会话后重试", err.Error()), nil
	}
	// 驱动退化到合成事件时，返回的"成功"是假象：光标没动、点击没发。
	// 必须按失败上报——否则上层会基于错误前提继续往下走。
	if route, unverifiable := computerEffectUnverifiable(result.Structured); unverifiable {
		return ComputerFailure("failed", "computer.effect_unverifiable",
			"驱动退化到合成事件（route="+route+"）：检查 cua-driver 是否为真实输入模式、桌面会话是否可交互",
			action+" 未真正生效"), nil
	}
	out := map[string]any{
		"status":   "ok",
		"provider": "cua-driver",
		"tool":     tool,
		"action":   action,
		"content":  result.Content,
	}
	if len(dropped) > 0 {
		out["dropped_args"] = dropped
	}
	if len(result.Structured) > 0 {
		var structured any
		if err := json.Unmarshal(result.Structured, &structured); err == nil {
			out["structured"] = structured
		} else {
			out["structured_raw"] = string(result.Structured)
		}
	}
	if result.IsError {
		out["is_error"] = true
	}
	return out, nil
}

func sortedActionNames(set map[string]bool) []string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
