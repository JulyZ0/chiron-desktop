package api

import (
	"regexp"
	"strings"
)

type ToolLevel string

const (
	ToolLevelRead     ToolLevel = "read"
	ToolLevelWrite    ToolLevel = "write"
	ToolLevelDelete   ToolLevel = "delete"
	ToolLevelExternal ToolLevel = "external"
)

var toolLevelPrefixes = []struct {
	prefix string
	level  ToolLevel
}{
	{"browser", ToolLevelExternal},
	{"computer", ToolLevelExternal},
	{"web_", ToolLevelExternal},
	{"mcp_", ToolLevelExternal},
}

var commandTools = map[string]bool{
	"shell_exec":        true,
	"execute_command":   true,
	"persistent_shell":  true,
	"execute_python":    true,
	"run_code":          true,
	"run_in_background": true,
}

var toolLevelTable = func() map[string]ToolLevel {
	table := make(map[string]ToolLevel, 64)
	add := func(level ToolLevel, names ...string) {
		for _, name := range names {
			table[name] = level
		}
	}
	add(ToolLevelRead,
		"read_file", "read_image", "ls", "glob_files", "grep_files", "search_files", "file_analyzer",
		"git_status", "git_log", "git_diff",
		"kb_list", "kb_search", "knowledge",
		"memory_search", "recall",
		"skill_list", "skill_discover", "skill_run",
		"compact_conversation",
		"graph_templates",
		"read_subagent_result", "read_tool_result", "read_archive", "list_subagent_runs", "job_output", "job_list",
		"lsp_definition", "lsp_diagnostics", "stderr_drain",
		"requirement_validate", "task_decompose", "tech_design", "prd_generate",
		"vision_analyze", "speech_to_text", "video_analyze",
		"tool",
	)
	add(ToolLevelWrite,
		"write_file", "edit_file", "replace_in_files",
		"git_commit", "git_branch",
		"graph_create",
		"remember", "media_create",
		"image_generate", "text_to_speech", "skill_generate",
		"subagent", "workflow_run", "graph_run",
		"rerun_subagent",
		"resume_subagent",
	)
	add(ToolLevelDelete, "job_kill", "forget", "delete_file", "kb_delete")
	add(ToolLevelExternal, "web_fetch", "web_search", "skill_install")
	return table
}()

var safeCommandRe = regexp.MustCompile(`(?i)^\s*(ls|dir|cat|type|head|tail|wc|pwd|echo|which|where|whoami|git\s+(status|log|diff|show)|python\s+--version|go\s+version|node\s+--version|npm\s+--version)\b`)

var destructiveCommandRe = regexp.MustCompile(`(?i)(\brm\b|\brmdir\b|\bdel\b|\berase\b|\bunlink\b|\bshutdown\b|\bkill\b|\bdrop\s+(table|database|schema)\b|\btruncate\b|\bdelete\s+from\b|git\s+(reset\s+--hard|clean\s+-[a-z]*f|push\s+--force)|format\b|mkfs\b|>\s*/dev/sd)`)

var commandArgKeys = []string{"command", "cmd", "script", "code", "source"}

func ToolLevelOf(name string, args map[string]any) ToolLevel {
	if commandTools[name] {
		command := commandText(args)
		if command == "" {
			return ToolLevelDelete
		}
		if destructiveCommandRe.MatchString(command) {
			return ToolLevelDelete
		}
		if safeCommandRe.MatchString(command) {
			return ToolLevelWrite
		}
		return ToolLevelDelete
	}
	if level, ok := toolLevelTable[name]; ok {
		return level
	}
	for _, entry := range toolLevelPrefixes {
		if strings.HasPrefix(name, entry.prefix) {
			return entry.level
		}
	}
	return ToolLevelWrite
}

func commandText(args map[string]any) string {
	if args == nil {
		return ""
	}
	for _, key := range commandArgKeys {
		if value, ok := args[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func RequiresConfirmation(level ToolLevel, mode string) bool {
	switch mode {
	case "yolo":
		return false
	case "ask":
		return level == ToolLevelWrite || level == ToolLevelDelete || level == ToolLevelExternal
	default:
		return level == ToolLevelDelete || level == ToolLevelExternal
	}
}

func RequiresSecondCheck(level ToolLevel) bool {
	return level == ToolLevelDelete || level == ToolLevelExternal
}

func ToolRollbackCapability(tool string) string {
	switch tool {
	case "write_file", "edit_file":
		return "auto"
	default:
		return "none"
	}
}
