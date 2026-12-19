package tools

import (
	"encoding/json"
	"sort"
	"strings"
)

// 桌面工具的参数名对齐。
//
// 问题现场：模型的 catalog 用面向人的参数名（`window` / `app`），而 cua-driver 对
// **未知参数是直接拒绝**（`unknown argument`）。两边版本一旦错开，模型传哪个名字都被拒，
// 看起来像"封装坏了"，实际是名字没对齐。
//
// 驱动启动时会做一次 `tools/list`，其中带 `inputSchema`。所以正确做法不是猜，
// 而是**按驱动声明的属性名对齐**：
//   - 驱动声明了就原样传；
//   - 没声明但存在已知别名，就换成驱动的名字；
//   - 都没有则丢弃并记下来，由上层给出「驱动接受哪些参数」的可读错误。
//
// schema 拿不到（驱动未声明/解析失败）时**原样透传**，保持改动前的行为——
// 宁可让驱动自己拒绝，也不要因为我们没拿到 schema 就悄悄丢参数。

// cuaParamAliases 是「同一个概念在两边可能叫的名字」。只放确实见过的写法，
// 不做无限猜测：猜错会把参数发到一个语义不同的字段上，比拒绝更糟。
var cuaParamAliases = map[string][]string{
	"window": {"window_id", "windowId", "window_title", "windowTitle", "handle", "target_window"},
	"app":    {"app_name", "appName", "application", "app_id", "bundle_id", "bundle"},
}

// alignComputerParams 按驱动声明的属性集对齐一次调用的参数。
//
// accepted 为 nil/空表示「schema 未知」，此时原样返回、不丢任何参数。
// 返回的 dropped 是驱动不接受、且没有可用别名的参数名（已排序，便于稳定断言）。
func alignComputerParams(accepted map[string]bool, params map[string]any) (
	out map[string]any, dropped []string,
) {
	if len(accepted) == 0 {
		return params, nil
	}
	out = make(map[string]any, len(params))
	for key, value := range params {
		if accepted[key] {
			out[key] = value
			continue
		}
		renamed := ""
		for _, alias := range cuaParamAliases[key] {
			if accepted[alias] {
				renamed = alias
				break
			}
		}
		if renamed != "" {
			out[renamed] = value
			continue
		}
		dropped = append(dropped, key)
	}
	sort.Strings(dropped)
	return out, dropped
}

// schemaPropertyNames 解析 JSON Schema 里 object.properties 的键名。
//
// 只关心"这个工具接受哪些参数名"，不实现完整 schema 校验——
// 参数值是否合法由驱动自己判，我们只解决名字对不上的问题。
func schemaPropertyNames(raw []byte) map[string]bool {
	if len(raw) == 0 {
		return nil
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil || len(schema.Properties) == 0 {
		return nil
	}
	names := make(map[string]bool, len(schema.Properties))
	for name := range schema.Properties {
		names[name] = true
	}
	return names
}

// sortedNames 把集合转成稳定的逗号分隔串（用于错误提示）。
func sortedNames(set map[string]bool) string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// computerEffectUnverifiable 判断驱动的返回是否属于「合成事件、效果不可验证」。
//
// 现场：`move_cursor` 返回成功，但 `route: synthetic_events`、`effect: unverifiable`，
// 光标实际没动。这类"成功"是假象，必须按失败上报——否则上层会以为动作做完了，
// 继续基于错误前提往下走（比直接报错危险得多）。
func computerEffectUnverifiable(structured []byte) (route string, unverifiable bool) {
	if len(structured) == 0 {
		return "", false
	}
	var payload struct {
		Route  string `json:"route"`
		Effect string `json:"effect"`
	}
	if err := json.Unmarshal(structured, &payload); err != nil {
		return "", false
	}
	route = strings.TrimSpace(payload.Route)
	if strings.EqualFold(strings.TrimSpace(payload.Effect), "unverifiable") {
		return route, true
	}
	if strings.HasPrefix(strings.ToLower(route), "synthetic") {
		return route, true
	}
	return route, false
}
