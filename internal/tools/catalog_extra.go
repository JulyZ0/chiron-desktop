package tools

import "encoding/json"

// extraToolDefs 是 Go 侧新增、Python AST 快照里没有的工具。
//
// 为什么不写进 catalog.json：它是 `scripts/gen_tool_catalog.py` 的生成物，
// 下次再生成会被覆盖。基线测试只校验「baseline 里的每个工具都在 Go 目录里」，
// 因此这里追加不会破坏与 Python 侧的一致性约束。
var extraToolDefs = []ToolDef{
	{
		Name:        "report_blocked",
		Description: "显式声明任务无法继续，并说明阻塞原因。调用后循环立即以 blocked 结束，不再请求模型。",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"reason": {"type": "string", "description": "无法继续的原因（必填）"},
				"details": {"type": "string", "description": "补充信息（可选）"},
				"suggestions": {"type": "array", "items": {"type": "string"}, "description": "建议用户采取的下一步（可选）"}
			},
			"required": ["reason"]
		}`),
		Source: ToolSourceBuiltin,
	},
}
