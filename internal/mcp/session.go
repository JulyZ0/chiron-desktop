package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Session 是一个已启动、可发请求的 MCP 连接。
//
// 读循环独占 Transport.Receive；请求按自增 id 与 pending 表关联。
// 服务端反向请求（sampling / elicitation）当前统一回 -32601：
// 没有注册处理器时声明这些能力只会让对端等到超时。
type Session struct {
	server    ServerDef
	transport Transport

	// RequestTimeout 是单次请求超时；零值用 MCPRequestTimeoutSeconds。
	RequestTimeout time.Duration

	nextID  atomic.Int64
	writeMu sync.Mutex

	mu           sync.Mutex
	pending      map[int64]chan rpcReply
	transportErr error
	closed       bool

	protocolVersion string
	capabilities    map[string]any
	serverInfo      map[string]any
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    any             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type rpcReply struct {
	msg rpcMessage
	err error
}

// NewSession 在已有 transport 上启动读循环；调用方随后应发 Initialize。
func NewSession(server ServerDef, transport Transport) *Session {
	session := &Session{
		server:    server,
		transport: transport,
		pending:   make(map[int64]chan rpcReply),
	}
	go session.readLoop()
	return session
}

// ConnectStdio 启动子进程、建会话并完成初始化。
func ConnectStdio(ctx context.Context, server ServerDef) (*Session, error) {
	if transport := server.Transport; transport != "" && transport != MCPTransportStdio {
		return nil, fmt.Errorf("MCP server %q transport %q is not stdio", server.Name, transport)
	}
	transport, err := StartStdioTransport(ctx, server)
	if err != nil {
		return nil, err
	}
	session := NewSession(server, transport)
	if err := session.Initialize(ctx); err != nil {
		_ = session.Close()
		return nil, err
	}
	return session, nil
}

// Server 返回连接对应的服务器定义。
func (s *Session) Server() ServerDef { return s.server }

// ProtocolVersion 返回协商后的协议版本。
func (s *Session) ProtocolVersion() string { return s.protocolVersion }

// ServerCapabilities 返回服务端声明的能力。
func (s *Session) ServerCapabilities() map[string]any { return s.capabilities }

// ServerInfo 返回服务端的 self-description。
func (s *Session) ServerInfo() map[string]any { return s.serverInfo }

// Initialize 发送 initialize 并完成协议版本协商。
func (s *Session) Initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": MCPProtocolVersion,
		"capabilities":    ClientCapabilities(s.server.Transport == MCPTransportHTTPSSE, false),
		"clientInfo":      map[string]any{"name": "chiron-desktop", "version": "1.0"},
	}
	var result struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
		ServerInfo      map[string]any `json:"serverInfo"`
	}
	if err := s.call(ctx, "initialize", params, &result); err != nil {
		return fmt.Errorf("MCP server %q initialize: %w", s.server.Name, err)
	}
	version, err := NegotiateProtocolVersion(result.ProtocolVersion)
	if err != nil {
		return fmt.Errorf("MCP server %q: %w", s.server.Name, err)
	}
	s.protocolVersion = version
	s.capabilities = result.Capabilities
	s.serverInfo = result.ServerInfo
	if err := s.notify("notifications/initialized", nil); err != nil {
		return fmt.Errorf("MCP server %q initialized notification: %w", s.server.Name, err)
	}
	return nil
}

// ListTools 拉取全部工具（自动翻页并应用 deny_tools）。
func (s *Session) ListTools(ctx context.Context) ([]MCPTool, error) {
	tools := make([]MCPTool, 0, 16)
	cursor := ""
	for page := 0; page < MCPMaxListPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var result struct {
			Tools      []rawTool `json:"tools"`
			NextCursor string    `json:"nextCursor"`
		}
		if err := s.call(ctx, "tools/list", params, &result); err != nil {
			return nil, fmt.Errorf("MCP server %q tools/list: %w", s.server.Name, err)
		}
		for _, raw := range result.Tools {
			localName := s.server.Name + "_" + raw.Name
			// 配置里的裸名与运行时的带前缀名都查：用户两种写法都可能用。
			if IsToolDenied(s.server, localName) || IsToolDenied(s.server, raw.Name) {
				continue
			}
			tools = append(tools, MCPTool{
				Name:        raw.Name,
				Description: raw.Description,
				InputSchema: raw.InputSchema,
				ServerName:  s.server.Name,
				LocalName:   localName,
				Annotations: raw.Annotations,
			})
		}
		if result.NextCursor == "" {
			return tools, nil
		}
		cursor = result.NextCursor
	}
	return nil, fmt.Errorf("MCP server %q tools/list exceeded %d pages", s.server.Name, MCPMaxListPages)
}

// CallTool 调用一个工具并把 content 数组压成文本。
func (s *Session) CallTool(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	var result struct {
		Content []map[string]any `json:"content"`
		IsError bool             `json:"isError"`
	}
	params := map[string]any{"name": name, "arguments": args}
	if err := s.call(ctx, "tools/call", params, &result); err != nil {
		return nil, fmt.Errorf("MCP server %q tools/call %s: %w", s.server.Name, name, err)
	}
	out := map[string]any{
		"server":  s.server.Name,
		"tool":    name,
		"content": mcpContentText(result.Content),
	}
	if result.IsError {
		out["is_error"] = true
	}
	return out, nil
}

// Close 关闭会话与传输。
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	pending := s.pending
	s.pending = make(map[int64]chan rpcReply)
	s.mu.Unlock()

	for _, ch := range pending {
		ch <- rpcReply{err: errors.New("MCP session closed")}
	}
	return s.transport.Close()
}

func (s *Session) readLoop() {
	for {
		payload, err := s.transport.Receive()
		if err != nil {
			s.failAll(fmt.Errorf("MCP server %q closed: %w", s.server.Name, err))
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			// 非 JSON 行直接跳过：规范要求日志走 stderr，但现实里
			// 不少服务端会往 stdout 打一行启动日志。
			continue
		}
		if msg.Method != "" {
			s.handleServerRequest(msg)
			continue
		}
		var id int64
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			continue
		}
		s.mu.Lock()
		ch, ok := s.pending[id]
		if ok {
			delete(s.pending, id)
		}
		s.mu.Unlock()
		if ok {
			ch <- rpcReply{msg: msg}
		}
	}
}

// handleServerRequest 响应服务端反向请求；没有处理器时回 -32601。
func (s *Session) handleServerRequest(msg rpcMessage) {
	if len(msg.ID) == 0 {
		// notifications/*：没有需要回应的内容。
		return
	}
	reply := map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(msg.ID),
		"error":   map[string]any{"code": -32601, "message": "method not found"},
	}
	payload, err := json.Marshal(reply)
	if err == nil {
		_ = s.send(payload)
	}
}

func (s *Session) call(ctx context.Context, method string, params any, out any) error {
	s.mu.Lock()
	if s.transportErr != nil {
		err := s.transportErr
		s.mu.Unlock()
		return err
	}
	if s.closed {
		s.mu.Unlock()
		return errors.New("MCP session is closed")
	}
	s.mu.Unlock()

	id := s.nextID.Add(1)
	replyCh := make(chan rpcReply, 1)
	s.mu.Lock()
	s.pending[id] = replyCh
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()

	body := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		body["params"] = params
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if err := s.send(payload); err != nil {
		return err
	}

	timeout := s.RequestTimeout
	if timeout <= 0 {
		timeout = time.Duration(MCPRequestTimeoutSeconds * float64(time.Second))
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("MCP request %s timed out after %s", method, timeout)
	case reply := <-replyCh:
		if reply.err != nil {
			return reply.err
		}
		if reply.msg.Error != nil {
			return MCPError{
				Code:      reply.msg.Error.Code,
				Message:   reply.msg.Error.Message,
				Data:      reply.msg.Error.Data,
				RequestID: id,
			}
		}
		if out == nil || len(reply.msg.Result) == 0 {
			return nil
		}
		return json.Unmarshal(reply.msg.Result, out)
	}
}

func (s *Session) notify(method string, params any) error {
	body := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		body["params"] = params
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return s.send(payload)
}

func (s *Session) send(payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.transport.Send(payload)
}

// failAll 在读循环结束时唤醒所有等待者，并记住传输层错误。
func (s *Session) failAll(err error) {
	s.mu.Lock()
	s.transportErr = err
	pending := s.pending
	s.pending = make(map[int64]chan rpcReply)
	s.mu.Unlock()

	for _, ch := range pending {
		ch <- rpcReply{err: err}
	}
}

type rawTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
}

// mcpContentText 把 tools/call 的 content 数组压成一段文本。
//
// 图片只留类型标记：把 base64 塞进工具结果会撑爆上下文，而模型
// 也无法直接从它里面得到有用信息。
func mcpContentText(content []map[string]any) string {
	parts := make([]string, 0, len(content))
	for _, item := range content {
		switch fmt.Sprint(item["type"]) {
		case "text":
			if text, ok := item["text"].(string); ok {
				parts = append(parts, text)
			}
		case "image":
			parts = append(parts, fmt.Sprintf("[image %v]", item["mimeType"]))
		case "resource":
			resource, ok := item["resource"].(map[string]any)
			if !ok {
				continue
			}
			if text, ok := resource["text"].(string); ok && text != "" {
				parts = append(parts, text)
			} else if uri, ok := resource["uri"].(string); ok {
				parts = append(parts, "[resource "+uri+"]")
			}
		default:
			if text, ok := item["text"].(string); ok {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n")
}
