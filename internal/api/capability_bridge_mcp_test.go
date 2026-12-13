package api

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/mcp"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// stubMCPTransport 在 Send 时按方法生成回复，避免 api 测试启动子进程。
type stubMCPTransport struct {
	replies chan []byte
	closed  chan struct{}
	once    sync.Once
}

func newStubMCPTransport() *stubMCPTransport {
	return &stubMCPTransport{
		replies: make(chan []byte, 8),
		closed:  make(chan struct{}),
	}
}

func (t *stubMCPTransport) Send(payload []byte) error {
	var request struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return err
	}
	var result any
	switch request.Method {
	case "tools/list":
		result = map[string]any{"tools": []any{
			map[string]any{"name": "echo", "description": "echo back"},
		}}
	case "tools/call":
		result = map[string]any{"content": []any{
			map[string]any{"type": "text", "text": "pong"},
		}}
	default:
		return nil
	}
	reply, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      request.ID,
		"result":  result,
	})
	if err != nil {
		return err
	}
	select {
	case t.replies <- reply:
	case <-t.closed:
	}
	return nil
}

func (t *stubMCPTransport) Receive() ([]byte, error) {
	select {
	case payload := <-t.replies:
		return payload, nil
	case <-t.closed:
		return nil, io.EOF
	}
}

func (t *stubMCPTransport) Close() error {
	t.once.Do(func() { close(t.closed) })
	return nil
}

func TestCapabilityBridgeMCP(t *testing.T) {
	transport := newStubMCPTransport()
	session := mcp.NewSession(mcp.ServerDef{Name: "helper"}, transport)
	defer func() { _ = session.Close() }()

	listed, err := session.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	registry := mcp.NewRegistry()
	registry.AddSession(session, listed)
	defer func() { _ = registry.Close() }()

	bridge := capabilityFromSkills(nil, registry)

	list, err := bridge(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	capabilities, _ := list["capabilities"].([]map[string]any)
	if len(capabilities) != 1 {
		t.Fatalf("capabilities=%+v", list["capabilities"])
	}
	if capabilities[0]["name"] != "helper_echo" || capabilities[0]["source"] != tools.SourceMCP {
		t.Fatalf("MCP 能力应带名前缀与 mcp 来源：%+v", capabilities[0])
	}

	result, err := bridge(context.Background(), "helper_echo", map[string]any{"text": "ping"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result["source"] != tools.SourceMCP {
		t.Fatalf("source=%v", result["source"])
	}
	inner, _ := result["result"].(map[string]any)
	if inner["content"] != "pong" {
		t.Fatalf("result=%+v", result)
	}
}
