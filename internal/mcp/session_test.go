package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// memoryTransport 是内存双工通道：outbound 是客户端发出的消息，
// inbound 是模拟服务端的回复。
type memoryTransport struct {
	inbound  chan []byte
	outbound chan []byte
	closed   chan struct{}
	once     sync.Once
}

func newMemoryTransport() *memoryTransport {
	return &memoryTransport{
		inbound:  make(chan []byte, 16),
		outbound: make(chan []byte, 16),
		closed:   make(chan struct{}),
	}
}

func (t *memoryTransport) Send(payload []byte) error {
	select {
	case t.outbound <- append([]byte(nil), payload...):
		return nil
	case <-t.closed:
		return io.EOF
	}
}

func (t *memoryTransport) Receive() ([]byte, error) {
	select {
	case payload := <-t.inbound:
		return payload, nil
	case <-t.closed:
		return nil, io.EOF
	}
}

func (t *memoryTransport) Close() error {
	t.once.Do(func() { close(t.closed) })
	return nil
}

func sendJSON(tr *memoryTransport, msg map[string]any) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return
	}
	select {
	case tr.inbound <- payload:
	case <-tr.closed:
	}
}

func serve(t *testing.T, tr *memoryTransport, handler func(rpcMessage)) {
	t.Helper()
	go func() {
		for {
			select {
			case <-tr.closed:
				return
			case payload := <-tr.outbound:
				var msg rpcMessage
				if json.Unmarshal(payload, &msg) != nil {
					continue
				}
				handler(msg)
			}
		}
	}()
}

func TestMCPInitializeAndListTools(t *testing.T) {
	tr := newMemoryTransport()
	server := ServerDef{
		Name:      "fs",
		Transport: MCPTransportStdio,
		DenyTools: map[string]struct{}{"fs_delete": {}},
	}
	session := NewSession(server, tr)
	defer func() { _ = session.Close() }()

	serve(t, tr, func(msg rpcMessage) {
		switch msg.Method {
		case "initialize":
			sendJSON(tr, map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": MCPProtocolVersion,
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "fake-fs"},
				},
			})
		case "tools/list":
			var params struct {
				Cursor string `json:"cursor"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			tools := []any{
				map[string]any{"name": "read", "description": "read a file", "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": "delete", "description": "delete a file"},
			}
			next := "page-2"
			if params.Cursor != "" {
				tools = []any{map[string]any{"name": "write", "description": "write a file"}}
				next = ""
			}
			sendJSON(tr, map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"tools": tools, "nextCursor": next},
			})
		}
	})

	ctx := context.Background()
	if err := session.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if session.ProtocolVersion() != MCPProtocolVersion {
		t.Fatalf("协议版本=%q", session.ProtocolVersion())
	}
	tools, err := session.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("应过滤掉 deny 的 delete，得到 %d 个：%+v", len(tools), tools)
	}
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.LocalName] = true
	}
	if !names["fs_read"] || !names["fs_write"] {
		t.Fatalf("工具名应带 server 前缀：%+v", names)
	}
}

func TestMCPCallTool(t *testing.T) {
	tr := newMemoryTransport()
	session := NewSession(ServerDef{Name: "fs"}, tr)
	defer func() { _ = session.Close() }()

	serve(t, tr, func(msg rpcMessage) {
		if msg.Method != "tools/call" {
			return
		}
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		if params.Name != "echo" || params.Arguments["text"] != "hi" {
			t.Errorf("请求参数不对：%+v", params)
		}
		sendJSON(tr, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"result": map[string]any{
				"content": []any{
					map[string]any{"type": "text", "text": "hello"},
					map[string]any{"type": "image", "mimeType": "image/png", "data": "..."},
				},
			},
		})
	})

	result, err := session.CallTool(context.Background(), "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result["content"] != "hello\n[image image/png]" {
		t.Fatalf("content=%q", result["content"])
	}
}

func TestMCPCallToolProtocolError(t *testing.T) {
	tr := newMemoryTransport()
	session := NewSession(ServerDef{Name: "fs"}, tr)
	defer func() { _ = session.Close() }()

	serve(t, tr, func(msg rpcMessage) {
		if msg.Method != "tools/call" {
			return
		}
		sendJSON(tr, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": -32601, "message": "no such tool"},
		})
	})

	_, err := session.CallTool(context.Background(), "missing", nil)
	if err == nil {
		t.Fatal("应当报错")
	}
	var mcpErr MCPError
	if !errors.As(err, &mcpErr) {
		t.Fatalf("应为 MCPError：%T %v", err, err)
	}
	if fmt.Sprint(mcpErr.Code) != "-32601" {
		t.Fatalf("错误码=%v", mcpErr.Code)
	}
}

func TestMCPRequestTimeout(t *testing.T) {
	tr := newMemoryTransport()
	session := NewSession(ServerDef{Name: "fs"}, tr)
	session.RequestTimeout = 30 * time.Millisecond
	defer func() { _ = session.Close() }()

	err := session.Initialize(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("应当超时：%v", err)
	}
}

// TestMCPStdioHelper 是子进程模式的假 MCP 服务端。
func TestMCPStdioHelper(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	encoder := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64<<10), maxMCPMessageBytes)
	for scanner.Scan() {
		var msg rpcMessage
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": MCPProtocolVersion,
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]any{"name": "helper"},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{
				map[string]any{
					"name":        "echo",
					"description": "echo back",
					"inputSchema": map[string]any{"type": "object"},
				},
			}}
		case "tools/call":
			result = map[string]any{"content": []any{
				map[string]any{"type": "text", "text": "pong"},
			}}
		default:
			continue
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}
	os.Exit(0)
}

func TestMCPStdioRoundTrip(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") == "1" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	server := ServerDef{
		Name:      "helper",
		Command:   exe,
		Args:      []string{"-test.run=TestMCPStdioHelper"},
		Env:       map[string]string{"GO_WANT_MCP_HELPER": "1"},
		Transport: MCPTransportStdio,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	session, err := ConnectStdio(ctx, server)
	if err != nil {
		t.Fatalf("ConnectStdio: %v", err)
	}
	defer func() { _ = session.Close() }()

	tools, err := session.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 1 || tools[0].LocalName != "helper_echo" {
		t.Fatalf("tools=%+v", tools)
	}

	result, err := session.CallTool(ctx, "echo", map[string]any{"text": "ping"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result["content"] != "pong" {
		t.Fatalf("content=%q", result["content"])
	}
}
