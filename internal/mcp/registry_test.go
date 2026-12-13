package mcp

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMCPParseConfig(t *testing.T) {
	payload := []byte(`{
	  "mcpServers": {
	    "fs": {
	      "command": "npx",
	      "args": ["-y", "server-fs"],
	      "env": {"TOKEN": "x"},
	      "readOnly": true,
	      "denyTools": ["fs_delete"]
	    },
	    "web": {"type": "sse", "url": "https://example.com/sse"},
	    "broken": {"readOnly": true}
	  }
	}`)

	loaded, err := ParseConfig(payload)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if len(loaded.Servers) != 1 {
		t.Fatalf("应只保留 stdio 且完整的服务器：%+v", loaded)
	}
	server := loaded.Servers[0]
	if server.Name != "fs" || !server.ReadOnly || server.Transport != MCPTransportStdio {
		t.Fatalf("字段解析不对：%+v", server)
	}
	if server.Env["TOKEN"] != "x" {
		t.Fatalf("env 丢失：%+v", server.Env)
	}
	if _, ok := server.DenyTools["fs_delete"]; !ok {
		t.Fatalf("denyTools 丢失：%+v", server.DenyTools)
	}
	if len(loaded.Warnings) != 2 {
		t.Fatalf("SSE 与缺 command 都应告警：%+v", loaded.Warnings)
	}
}

func TestMCPLoadProjectConfigMissing(t *testing.T) {
	loaded, err := LoadProjectConfig(t.TempDir())
	if err != nil {
		t.Fatalf("缺失文件不应报错：%v", err)
	}
	if len(loaded.Servers) != 0 {
		t.Fatalf("空目录应没有服务器：%+v", loaded)
	}
}

func TestMCPRegistryAggregatesSession(t *testing.T) {
	tr := newMemoryTransport()
	session := NewSession(ServerDef{Name: "fs"}, tr)
	defer func() { _ = session.Close() }()

	serve(t, tr, func(msg rpcMessage) {
		switch msg.Method {
		case "tools/list":
			sendJSON(tr, map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{"tools": []any{
					map[string]any{"name": "read", "description": "read a file"},
				}},
			})
		case "tools/call":
			sendJSON(tr, map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{"content": []any{
					map[string]any{"type": "text", "text": "ok"},
				}},
			})
		}
	})

	tools, err := session.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	registry := NewRegistry()
	registry.AddSession(session, tools)
	defer func() { _ = registry.Close() }()

	capabilities := registry.Capabilities()
	if len(capabilities) != 1 || capabilities[0].Name != "fs_read" {
		t.Fatalf("能力聚合不对：%+v", capabilities)
	}
	if !registry.Has("fs_read") {
		t.Fatal("Has(fs_read) 应为 true")
	}

	result, ok, err := registry.Execute(context.Background(), "fs_read", nil)
	if !ok || err != nil {
		t.Fatalf("Execute ok=%v err=%v", ok, err)
	}
	if result["content"] != "ok" {
		t.Fatalf("结果不对：%+v", result)
	}

	if _, ok, err := registry.Execute(context.Background(), "missing", nil); ok || err != nil {
		t.Fatalf("未知工具应返回 ok=false err=nil：%v %v", ok, err)
	}
}

func TestMCPConnectServersRejectsWritable(t *testing.T) {
	registry := ConnectServers(context.Background(), []ServerDef{{
		Name:    "write",
		Command: "definitely-not-a-real-command",
	}}, ConnectOptions{Role: MCPRoleEngine})
	defer func() { _ = registry.Close() }()

	if len(registry.Capabilities()) != 0 {
		t.Fatalf("非只读服务器不应被连接：%+v", registry.Capabilities())
	}
	issues := registry.Errors()
	if len(issues) != 1 || !strings.Contains(issues[0], "not declared read-only") {
		t.Fatalf("应给出只读门控错误：%+v", issues)
	}
}

func TestMCPConnectServersStdio(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") == "1" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	registry := ConnectServers(context.Background(), []ServerDef{{
		Name:      "helper",
		Command:   exe,
		Args:      []string{"-test.run=TestMCPStdioHelper"},
		Env:       map[string]string{"GO_WANT_MCP_HELPER": "1"},
		Transport: MCPTransportStdio,
		ReadOnly:  true,
	}}, ConnectOptions{Role: MCPRoleEngine, Timeout: 20 * time.Second})
	defer func() { _ = registry.Close() }()

	capabilities := registry.Capabilities()
	if len(capabilities) != 1 || capabilities[0].Name != "helper_echo" {
		t.Fatalf("caps=%+v errors=%v", capabilities, registry.Errors())
	}
	result, ok, err := registry.Execute(context.Background(), "helper_echo", map[string]any{"text": "ping"})
	if !ok || err != nil {
		t.Fatalf("Execute ok=%v err=%v", ok, err)
	}
	if result["content"] != "pong" {
		t.Fatalf("content=%q", result["content"])
	}
}
