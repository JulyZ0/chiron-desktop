package tools_test

import (
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

func TestCanonicalToolName(t *testing.T) {
	cases := map[string]string{
		"shell_exec":   "execute_command",
		"search_files": "glob_files",
		"task":         "subagent",
		"read_file":    "read_file", // 没有别名保持原样
	}
	for input, want := range cases {
		if got := tools.CanonicalToolName(input); got != want {
			t.Errorf("tools.CanonicalToolName(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestIsExecutorTool(t *testing.T) {
	// 规范名与兼容名都算实现。
	for _, name := range []string{"execute_command", "shell_exec", "glob_files", "search_files", "write_file"} {
		if !tools.IsExecutorTool(name) {
			t.Errorf("%q 应当可执行", name)
		}
	}
	// 目录里没有、执行器也没实现的名字（防止 IsExecutorTool 退化成"什么都 true"）。
	for _, name := range []string{"browser_navigate", "mcp_probe", "nonexistent_tool_xyz"} {
		if tools.IsExecutorTool(name) {
			t.Errorf("%q 不该被当成可执行", name)
		}
	}
}

func TestToOpenAIToolsOnlyRoutable(t *testing.T) {
	decls, err := tools.ToOpenAITools()
	if err != nil {
		t.Fatalf("加载目录失败：%v", err)
	}
	if len(decls) == 0 {
		t.Fatal("声明列表不该为空")
	}
	for _, decl := range decls {
		name := decl.Function.Name
		if !tools.IsRoutableTool(name) {
			t.Errorf("不可路由的工具出现在声明里：%s", name)
		}
		// 仍未实现的能力一个都不该出现（P8 起 39 个工具已接入执行器）。
		for _, retired := range []string{"browser_", "mcp_", "delegate_task"} {
			if strings.Contains(name, retired) {
				t.Errorf("未实现工具 %s 仍在声明里", name)
			}
		}
	}
	// 三个名字错配都应当有且仅有一个规范入口。
	names := make(map[string]int, len(decls))
	for _, decl := range decls {
		names[decl.Function.Name]++
	}
	if names["shell_exec"] != 1 {
		t.Fatalf("目录应保留 shell_exec（别名到 execute_command）：%v", names)
	}
}

func TestModeToolNamesAreRoutable(t *testing.T) {
	for _, name := range agent.CoreToolNames {
		if !tools.IsRoutableTool(name) {
			t.Errorf("CoreToolNames 里的 %q 不可路由", name)
		}
	}
	for _, name := range agent.CodeToolNames {
		if !tools.IsRoutableTool(name) {
			t.Errorf("CodeToolNames 里的 %q 不可路由", name)
		}
	}
}

func TestRoutableToolNamesMatchesCatalog(t *testing.T) {
	names := tools.RoutableToolNames()
	if len(names) == 0 {
		t.Fatal("可路由名单不该为空")
	}
	for _, name := range names {
		if _, ok := tools.LookupTool(name); !ok {
			t.Errorf("可路由名单里的 %q 不在目录中", name)
		}
	}
	// subagent 在目录里且由上层拦截。
	found := false
	for _, name := range names {
		if name == "subagent" {
			found = true
		}
	}
	if !found {
		t.Fatal("subagent 应当可路由")
	}
}
