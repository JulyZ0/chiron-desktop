package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	netcfg "github.com/JulyZ0/chiron-desktop/internal/config/netcfg"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	protocolVersion = 1

	updateAgentMessage = "agent_message_chunk"
	updateAgentThought = "agent_thought_chunk"
	updateToolCall     = "tool_call"
	updateToolCallDone = "tool_call_update"

	stopEndTurn    = "end_turn"
	stopMaxTokens  = "max_tokens"
	stopCancelled  = "cancelled"
	stopRefusal    = "refusal"
	stopMaxTurns   = "max_turn_requests"
	gatewayTimeout = 300 * time.Second
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

type conn struct {
	gateway string
	token   string
	client  *http.Client

	mu      sync.Mutex
	out     *bufio.Writer
	nextID  int //nolint:unused // 与 callClient 配套的双向调用机制，待接线
	waiters map[int]chan json.RawMessage

	cancelMu   sync.Mutex
	cancelling map[string]context.CancelFunc
}

func newConn(gateway, token string) *conn {
	return &conn{
		gateway:    strings.TrimRight(gateway, "/"),
		token:      token,
		client:     &http.Client{Timeout: gatewayTimeout},
		out:        bufio.NewWriter(os.Stdout),
		waiters:    map[int]chan json.RawMessage{},
		cancelling: map[string]context.CancelFunc{},
	}
}

func (c *conn) write(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("acp: marshal outbound failed: %v", err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.out.Write(b)
	_ = c.out.WriteByte('\n')
	if err := c.out.Flush(); err != nil {
		log.Printf("acp: flush failed: %v", err)
	}
}

func (c *conn) reply(id json.RawMessage, result any, rerr *rpcError) {
	if len(id) == 0 {
		return
	}
	c.write(rpcResponse{JSONRPC: "2.0", ID: id, Result: result, Error: rerr})
}

func (c *conn) notifySessionUpdate(sessionID string, update map[string]any) {
	c.write(rpcNotification{
		JSONRPC: "2.0",
		Method:  "session/update",
		Params:  map[string]any{"sessionId": sessionID, "update": update},
	})
}

//nolint:unused // 保留：ACP 反向调用（server→client）的封装，当前只处理正向请求
func (c *conn) callClient(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan json.RawMessage, 1)
	c.waiters[id] = ch
	c.mu.Unlock()

	c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})

	select {
	case res := <-ch:
		return res, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.waiters, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *conn) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.gateway+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("gateway %s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("gateway %s %s: bad JSON: %w", method, path, err)
		}
	}
	return nil
}

func (c *conn) handleInitialize(id json.RawMessage, _ json.RawMessage) {
	authMethods := []map[string]any{}
	if c.token == "" {
		authMethods = append(authMethods, map[string]any{
			"id":          "chiron-token",
			"name":        "Chiron API token",
			"description": "Set CHIRON_ACP_TOKEN to a Chiron API token (or JWT) before starting chiron-acp.",
		})
	}
	c.reply(id, map[string]any{
		"protocolVersion": protocolVersion,
		"agentCapabilities": map[string]any{
			"promptCapabilities": map[string]any{
				"image":           false,
				"audio":           false,
				"embeddedContext": false,
			},
		},
		"authMethods": authMethods,
	}, nil)
}

func (c *conn) handleAuthenticate(id json.RawMessage) {
	if c.token == "" {
		c.reply(id, nil, &rpcError{
			Code:    codeInvalidParams,
			Message: "no token configured: set CHIRON_ACP_TOKEN",
		})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.doJSON(ctx, http.MethodGet, "/v1/models", nil, nil); err != nil {
		c.reply(id, nil, &rpcError{Code: codeInvalidParams, Message: "authentication failed: " + err.Error()})
		return
	}
	c.reply(id, map[string]any{}, nil)
}

func (c *conn) handleSessionNew(id json.RawMessage, params json.RawMessage) {
	var p struct {
		Cwd        string         `json:"cwd"`
		McpServers []any          `json:"mcpServers"`
		Meta       map[string]any `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var resp struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
		ID string `json:"id"`
	}
	body := map[string]any{
		"title":      "ACP session",
		"llm_config": map[string]any{},
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/conversations", body, &resp); err != nil {
		c.reply(id, nil, &rpcError{Code: codeInternalError, Message: "failed to create session: " + err.Error()})
		return
	}
	sessionID := resp.Data.ID
	if sessionID == "" {
		sessionID = resp.ID
	}
	if sessionID == "" {
		c.reply(id, nil, &rpcError{Code: codeInternalError, Message: "gateway did not return a session id"})
		return
	}
	c.reply(id, map[string]any{"sessionId": sessionID}, nil)
}

func (c *conn) handleSessionPrompt(id json.RawMessage, params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		c.reply(id, nil, &rpcError{Code: codeInvalidParams, Message: "invalid params: " + err.Error()})
		return
	}
	if p.SessionID == "" {
		c.reply(id, nil, &rpcError{Code: codeInvalidParams, Message: "sessionId is required"})
		return
	}
	var sb strings.Builder
	for _, b := range p.Prompt {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	content := strings.TrimSpace(sb.String())
	if content == "" {
		c.reply(id, nil, &rpcError{Code: codeInvalidParams, Message: "prompt must contain text"})
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.cancelMu.Lock()
	c.cancelling[p.SessionID] = cancel
	c.cancelMu.Unlock()
	defer func() {
		c.cancelMu.Lock()
		delete(c.cancelling, p.SessionID)
		c.cancelMu.Unlock()
	}()

	stop, err := c.streamPrompt(ctx, p.SessionID, content)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			c.reply(id, map[string]any{"stopReason": stopCancelled}, nil)
			return
		}
		c.reply(id, nil, &rpcError{Code: codeInternalError, Message: err.Error()})
		return
	}
	c.reply(id, map[string]any{"stopReason": stop}, nil)
}

func (c *conn) handleSessionCancel(params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	c.cancelMu.Lock()
	cancel := c.cancelling[p.SessionID]
	c.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
	ctx, cancelCtx := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelCtx()
	_ = c.doJSON(ctx, http.MethodPost, "/v1/agent/interrupt",
		map[string]any{"session_id": p.SessionID}, nil)
}

func (c *conn) streamPrompt(ctx context.Context, sessionID, content string) (string, error) {
	payload := map[string]any{
		"content":    content,
		"session_id": sessionID,
		"llm_config": map[string]any{"mode": "normal"},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.gateway+"/v1/agent/submit", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	streamClient := &http.Client{}
	resp, err := streamClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("submit failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return "", fmt.Errorf("submit rejected: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	body := bufio.NewReaderSize(resp.Body, 64*1024)
	isSSE := strings.Contains(contentType, "text/event-stream")
	if !isSSE {
		if head, _ := body.Peek(4096); looksLikeSSE(head) {
			isSSE = true
		}
	}
	if !isSSE {
		raw, _ := io.ReadAll(io.LimitReader(body, 64*1024))
		text := strings.TrimSpace(string(raw))
		if resp.StatusCode == http.StatusAccepted {
			return "", fmt.Errorf(
				"gateway accepted the turn (202) but returned no event stream (%s); "+
					"cannot report an assistant terminal state — body: %s",
				contentType, truncateForLog(text))
		}
		if stop, ok := terminalStopFromJSON(text); ok {
			return stop, nil
		}
		return "", fmt.Errorf("submit returned %s (status %d) without an event stream: %s",
			contentType, resp.StatusCode, truncateForLog(text))
	}

	stop := stopEndTurn
	sawAnyEvent := false
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payloadText := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payloadText == "" || payloadText == "[DONE]" {
			continue
		}
		var ev struct {
			Type      string `json:"type"`
			Content   string `json:"content"`
			ID        string `json:"tool_call_id"`
			Name      string `json:"tool_name"`
			Arguments string `json:"tool_arguments"`
			Error     string `json:"error"`
			Stop      string `json:"stop_reason"`
		}
		if err := json.Unmarshal([]byte(payloadText), &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "text":
			if ev.Content != "" {
				sawAnyEvent = true
				c.notifySessionUpdate(sessionID, map[string]any{
					"sessionUpdate": updateAgentMessage,
					"content":       map[string]any{"type": "text", "text": ev.Content},
				})
			}
		case "thinking":
			if ev.Content != "" {
				sawAnyEvent = true
				c.notifySessionUpdate(sessionID, map[string]any{
					"sessionUpdate": updateAgentThought,
					"content":       map[string]any{"type": "text", "text": ev.Content},
				})
			}
		case "tool_call":
			sawAnyEvent = true
			c.notifySessionUpdate(sessionID, map[string]any{
				"sessionUpdate": updateToolCall,
				"toolCallId":    ev.ID,
				"title":         ev.Name,
				"kind":          "other",
				"status":        "in_progress",
				"rawInput":      ev.Arguments,
			})
		case "tool_result":
			sawAnyEvent = true
			status := "completed"
			if strings.Contains(ev.Content, `"error"`) {
				status = "failed"
			}
			c.notifySessionUpdate(sessionID, map[string]any{
				"sessionUpdate": updateToolCallDone,
				"toolCallId":    ev.ID,
				"status":        status,
				"rawOutput":     ev.Content,
			})
		case "error":
			if ev.Error != "" {
				c.notifySessionUpdate(sessionID, map[string]any{
					"sessionUpdate": updateAgentMessage,
					"content":       map[string]any{"type": "text", "text": "\n[error] " + ev.Error},
				})
			}
			return stopRefusal, nil
		case "cancelled":
			return stopCancelled, nil
		case "done":
			if !sawAnyEvent && ev.Stop == "" {
				continue
			}
			return stop, nil
		case "turn_done":
			if !sawAnyEvent {
				return "", fmt.Errorf("turn finished without any assistant output (session=%s)", sessionID)
			}
			return stop, nil
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return stopCancelled, context.Canceled
		}
		return "", fmt.Errorf("stream read failed: %w", err)
	}
	return "", fmt.Errorf("event stream ended without a terminal turn event (session=%s)", sessionID)
}

func truncateForLog(s string) string {
	const limit = 512
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "…"
}

func looksLikeSSE(head []byte) bool {
	if len(head) == 0 {
		return false
	}
	for _, line := range strings.Split(string(head), "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "data:"),
			strings.HasPrefix(trimmed, "event:"),
			strings.HasPrefix(trimmed, "id:"),
			strings.HasPrefix(trimmed, "retry:"),
			strings.HasPrefix(trimmed, ":"):
			return true
		default:
			return false
		}
	}
	return false
}

func terminalStopFromJSON(body string) (string, bool) {
	if body == "" {
		return "", false
	}
	var probe struct {
		OK        *bool  `json:"ok"`
		Success   *bool  `json:"success"`
		Error     string `json:"error"`
		Stop      string `json:"stop_reason"`
		StopCamel string `json:"stopReason"`
	}
	if err := json.Unmarshal([]byte(body), &probe); err != nil {
		return "", false
	}
	if probe.Error != "" {
		return "", false
	}
	if probe.OK != nil && !*probe.OK {
		return "", false
	}
	if probe.Success != nil && !*probe.Success {
		return "", false
	}
	stop := probe.Stop
	if stop == "" {
		stop = probe.StopCamel
	}
	switch stop {
	case stopEndTurn, stopMaxTokens, stopCancelled, stopRefusal, stopMaxTurns:
		return stop, true
	}
	return "", false
}

func (c *conn) dispatch(ctx context.Context, raw []byte) {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		c.write(rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: codeParseError, Message: "invalid JSON"},
		})
		return
	}

	switch req.Method {
	case "initialize":
		c.handleInitialize(req.ID, req.Params)
	case "authenticate":
		c.handleAuthenticate(req.ID)
	case "session/new":
		c.handleSessionNew(req.ID, req.Params)
	case "session/prompt":
		go func(id json.RawMessage, params json.RawMessage) {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("chiron-acp: session/prompt panic: %v", r)
					c.reply(id, nil, &rpcError{Code: codeInternalError, Message: "internal error"})
				}
			}()
			c.handleSessionPrompt(id, params)
		}(req.ID, req.Params)
	case "session/cancel":
		c.handleSessionCancel(req.Params)
	default:
		if len(req.ID) > 0 && req.Method == "" {
			var n int
			if err := json.Unmarshal(req.ID, &n); err == nil {
				c.mu.Lock()
				ch := c.waiters[n]
				delete(c.waiters, n)
				c.mu.Unlock()
				if ch != nil {
					ch <- req.Params
				}
				return
			}
		}
		c.reply(req.ID, nil, &rpcError{
			Code:    codeMethodNotFound,
			Message: "method not supported by chiron-acp: " + req.Method,
		})
	}
}

func main() {
	gateway := os.Getenv("CHIRON_GATEWAY_URL")
	if gateway == "" {
		gateway = netcfg.LocalURL(netcfg.StandaloneGatewayPort)
	}
	token := strings.TrimSpace(os.Getenv("CHIRON_ACP_TOKEN"))

	log.SetOutput(os.Stderr)
	log.Printf("chiron-acp started (gateway=%s, token=%s)", gateway, tokenState(token))

	c := newConn(gateway, token)
	ctx := context.Background()

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		c.dispatch(ctx, line)
	}
	if err := scanner.Err(); err != nil {
		log.Printf("chiron-acp: stdin read failed: %v", err)
	}
	log.Printf("chiron-acp: stdin closed, exiting")
}

func tokenState(token string) string {
	if token == "" {
		return "missing (set CHIRON_ACP_TOKEN)"
	}
	return "set"
}
