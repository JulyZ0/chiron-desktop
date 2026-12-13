package tools

import "encoding/json"

// schemaOverrides 补全 catalog.json 里 `properties: {}` 的工具参数。
//
// 为什么不在 JSON 里改：catalog.json 是 Python 侧 AST 生成的快照，
// 下次再生成会被覆盖。参数契约属于 Go 执行器，放在代码里跟实现一起演进。
//
// 只列需要补的工具；已有完整 schema 的不覆盖（withSchemaOverride 按名精确替换，
// 这里出现的都是空 schema 的工具）。
var schemaOverrides = map[string]json.RawMessage{
	"ask_user": json.RawMessage(`{
		"type": "object",
		"properties": {
			"question": {"type": "string", "description": "要问用户的问题"},
			"options": {"type": "array", "items": {"type": "string"}, "description": "可选项（可选）"}
		},
		"required": ["question"]
	}`),
	"best_of_n": json.RawMessage(`{
		"type": "object",
		"properties": {
			"task": {"type": "string", "description": "要完成的任务"},
			"candidates": {"type": "array", "items": {"type": "string"}, "description": "已有候选（可选，留空则由模型生成）"},
			"criteria": {"type": "string", "description": "评审标准"},
			"n": {"type": "integer", "default": 3, "description": "生成候选数（2-5）"}
		},
		"required": ["task"]
	}`),
	"compact_conversation": json.RawMessage(`{
		"type": "object",
		"properties": {
			"reason": {"type": "string", "description": "为什么需要压缩"},
			"keep_recent": {"type": "integer", "description": "保留最近多少条消息"}
		}
	}`),
	"read_tool_result": json.RawMessage(`{
		"type": "object",
		"properties": {
			"result_ref": {"type": "string", "description": "工具结果引用（sp_ 开头）"},
			"offset": {"type": "integer", "default": 0, "description": "起始字符偏移"},
			"limit": {"type": "integer", "default": 8000, "description": "本次返回字符数（上限 32KB）"}
		},
		"required": ["result_ref"]
	}`),
	"read_archive": json.RawMessage(`{
		"type": "object",
		"properties": {
			"ref": {"type": "string", "description": "归档引用（arc_ 开头）"},
			"offset": {"type": "integer", "default": 0},
			"limit": {"type": "integer", "default": 8000, "description": "本次返回字符数（上限 64KB）"}
		},
		"required": ["ref"]
	}`),
	"list_subagent_runs": json.RawMessage(`{
		"type": "object",
		"properties": {
			"limit": {"type": "integer", "default": 20},
			"status": {"type": "string", "description": "按状态过滤（可选）"}
		}
	}`),
	"read_subagent_result": json.RawMessage(`{
		"type": "object",
		"properties": {
			"run_id": {"type": "string"},
			"include_steps": {"type": "boolean", "default": true},
			"max_steps": {"type": "integer", "default": 20}
		},
		"required": ["run_id"]
	}`),
	"rerun_subagent": json.RawMessage(`{
		"type": "object",
		"properties": {
			"run_id": {"type": "string"},
			"task_override": {"type": "string", "description": "替换原任务（可选）"}
		},
		"required": ["run_id"]
	}`),
	"resume_subagent": json.RawMessage(`{
		"type": "object",
		"properties": {
			"run_id": {"type": "string"},
			"instruction": {"type": "string", "description": "续跑时追加的指令"},
			"at_step": {"type": "integer", "default": -1, "description": "从第几步续跑（-1 表示最后一步）"}
		},
		"required": ["run_id"]
	}`),
	"remember": json.RawMessage(`{
		"type": "object",
		"properties": {
			"key": {"type": "string", "description": "记忆条目名"},
			"value": {"description": "记忆内容（字符串或 JSON 值）"},
			"slot": {"type": "string", "enum": ["identity", "preference", "decision", "fact"], "default": "fact"}
		},
		"required": ["key", "value"]
	}`),
	"recall": json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "检索关键词（留空则按 slot 全量）"},
			"slot": {"type": "string", "enum": ["identity", "preference", "decision", "fact"]}
		}
	}`),
	"forget": json.RawMessage(`{
		"type": "object",
		"properties": {
			"key": {"type": "string"},
			"slot": {"type": "string", "enum": ["identity", "preference", "decision", "fact"]}
		},
		"required": ["key"]
	}`),
	"memory_search": json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string"},
			"limit": {"type": "integer", "default": 10}
		},
		"required": ["query"]
	}`),
	"kb_list": json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "按名称过滤（可选）"},
			"limit": {"type": "integer", "default": 20}
		}
	}`),
	"kb_search": json.RawMessage(`{
		"type": "object",
		"properties": {
			"kb_id": {"type": "string", "description": "知识库 id（留空则搜索全部可访问知识库）"},
			"query": {"type": "string"},
			"top_k": {"type": "integer", "default": 5}
		},
		"required": ["query"]
	}`),
	"skill_list": json.RawMessage(`{"type": "object", "properties": {}}`),
	"skill_discover": json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": {"type": "string", "description": "技能仓库或 SKILL.md 地址"}
		},
		"required": ["url"]
	}`),
	"skill_install": json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": {"type": "string", "description": "远程地址"},
			"inline": {"type": "string", "description": "SKILL.md 内容"},
			"file": {"type": "string", "description": "本地 SKILL.md 或技能目录"}
		}
	}`),
	"skill_run": json.RawMessage(`{
		"type": "object",
		"properties": {
			"name": {"type": "string"},
			"params": {"type": "object", "description": "传给技能的参数"}
		},
		"required": ["name"]
	}`),
	"skill_generate": json.RawMessage(`{
		"type": "object",
		"properties": {
			"description": {"type": "string", "description": "技能要解决的问题"},
			"name": {"type": "string", "description": "技能名（可选）"},
			"install": {"type": "boolean", "default": false, "description": "生成后直接安装"}
		},
		"required": ["description"]
	}`),
	"tool_search": json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "按名称/描述搜索"},
			"limit": {"type": "integer", "default": 20}
		}
	}`),
	"use_capability": json.RawMessage(`{
		"type": "object",
		"properties": {
			"name": {"type": "string", "description": "能力名；留空则列出可用能力"},
			"arguments": {"type": "object", "description": "能力参数"}
		}
	}`),
	"prd_generate": json.RawMessage(`{
		"type": "object",
		"properties": {
			"description": {"type": "string"},
			"context": {"type": "string"}
		},
		"required": ["description"]
	}`),
	"tech_design": json.RawMessage(`{
		"type": "object",
		"properties": {"prd": {"type": "string"}},
		"required": ["prd"]
	}`),
	"task_decompose": json.RawMessage(`{
		"type": "object",
		"properties": {"prd": {"type": "string"}},
		"required": ["prd"]
	}`),
	"requirement_validate": json.RawMessage(`{
		"type": "object",
		"properties": {"requirements": {"type": "string"}},
		"required": ["requirements"]
	}`),
	"execute_python": json.RawMessage(`{
		"type": "object",
		"properties": {
			"code": {"type": "string", "description": "要执行的 Python 代码"},
			"timeout": {"type": "integer", "default": 60, "description": "超时秒数（1-300）"}
		},
		"required": ["code"]
	}`),
	"run_code": json.RawMessage(`{
		"type": "object",
		"properties": {
			"code": {"type": "string"},
			"description": {"type": "string"},
			"language": {"type": "string", "enum": ["python", "shell"], "default": "python"},
			"timeout": {"type": "integer", "default": 60}
		},
		"required": ["code"]
	}`),
	"replace_in_files": json.RawMessage(`{
		"type": "object",
		"properties": {
			"old": {"type": "string", "description": "要查找的文本或正则"},
			"new": {"type": "string", "description": "替换文本"},
			"path": {"type": "string", "default": ".", "description": "搜索根目录（相对工作区）"},
			"glob": {"type": "string", "default": "*", "description": "文件名过滤，如 *.go"},
			"regex": {"type": "boolean", "default": false},
			"dry_run": {"type": "boolean", "default": true, "description": "默认只预览"},
			"max_files": {"type": "integer", "default": 200}
		},
		"required": ["old", "new"]
	}`),
	"outline_file": json.RawMessage(`{
		"type": "object",
		"properties": {"path": {"type": "string"}},
		"required": ["path"]
	}`),
	"persistent_shell": json.RawMessage(`{
		"type": "object",
		"properties": {
			"command": {"type": "string"},
			"session_id": {"type": "string", "description": "会话标识（默认当前会话）"},
			"reset": {"type": "boolean", "description": "重置 cwd/env"},
			"timeout": {"type": "integer", "default": 120}
		},
		"required": ["command"]
	}`),
	"read_image": json.RawMessage(`{
		"type": "object",
		"properties": {"path": {"type": "string"}},
		"required": ["path"]
	}`),
	"file_analyzer": json.RawMessage(`{
		"type": "object",
		"properties": {
			"file_url": {"type": "string", "description": "本地路径或 http(s) 地址"},
			"prompt": {"type": "string", "description": "图片/视频的分析提示"},
			"detail": {"type": "string", "enum": ["auto", "low", "high"], "default": "auto"}
		},
		"required": ["file_url"]
	}`),
	"media_create": json.RawMessage(`{
		"type": "object",
		"properties": {
			"name": {"type": "string", "description": "资产文件名"},
			"source_path": {"type": "string", "description": "工作区内已有文件的路径"},
			"data_base64": {"type": "string", "description": "base64 内容"},
			"content": {"type": "string", "description": "纯文本内容"},
			"mime": {"type": "string"}
		}
	}`),
	"vision_analyze": json.RawMessage(`{
		"type": "object",
		"properties": {
			"image_url": {"type": "string", "description": "http(s)、data URL 或工作区路径"},
			"prompt": {"type": "string"},
			"detail": {"type": "string", "enum": ["auto", "low", "high"], "default": "auto"}
		},
		"required": ["image_url"]
	}`),
	"image_generate": json.RawMessage(`{
		"type": "object",
		"properties": {
			"prompt": {"type": "string"},
			"width": {"type": "integer", "default": 1024},
			"height": {"type": "integer", "default": 1024},
			"category": {"type": "string"}
		},
		"required": ["prompt"]
	}`),
	"speech_to_text": json.RawMessage(`{
		"type": "object",
		"properties": {
			"audio_url": {"type": "string", "description": "音频地址或工作区路径"},
			"language": {"type": "string"},
			"prompt": {"type": "string"}
		},
		"required": ["audio_url"]
	}`),
	"text_to_speech": json.RawMessage(`{
		"type": "object",
		"properties": {
			"text": {"type": "string"},
			"voice": {"type": "string"},
			"output_format": {"type": "string", "default": "mp3"},
			"speed": {"type": "number", "default": 1}
		},
		"required": ["text"]
	}`),
	"video_analyze": json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "视频文件路径"},
			"prompt": {"type": "string"},
			"max_frames": {"type": "integer", "default": 6}
		},
		"required": ["path"]
	}`),
}

// withSchemaOverride 用 Go 侧参数契约替换空 schema。
//
// 只补**真正为空**的声明：基线里已有完整参数的工具（ask_user、run_code 等）
// 保留原契约，覆盖会与 Python 基线测试冲突，也没有必要。
func withSchemaOverride(def ToolDef) ToolDef {
	override, ok := schemaOverrides[def.Name]
	if !ok || !hasEmptySchema(def.Parameters) {
		return def
	}
	def.Parameters = override
	return def
}

// hasEmptySchema 判断声明是否没有可用的参数属性。
func hasEmptySchema(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var shape struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return false
	}
	return len(shape.Properties) == 0
}
