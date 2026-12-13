package mcp

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Capability 是 MCP 暴露给 use_capability 的一项能力。
type Capability struct {
	Name        string
	Description string
	Server      string
}

// Registry 聚合多个 MCP 会话的工具。
//
// 工具名使用 `{server}_{tool}`，与 ServerDef.DenyTools 的前缀约定一致。
type Registry struct {
	mu       sync.RWMutex
	sessions []*Session
	tools    map[string]registryTool
	errors   []string
	closed   bool
}

type registryTool struct {
	tool    MCPTool
	session *Session
}

// NewRegistry 建一个空注册表。
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]registryTool)}
}

// AddSession 把一个已完成初始化的会话加入聚合。
func (r *Registry) AddSession(session *Session, tools []MCPTool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.sessions = append(r.sessions, session)
	for _, tool := range tools {
		name := tool.LocalName
		if name == "" {
			name = tool.ServerName + "_" + tool.Name
			tool.LocalName = name
		}
		r.tools[name] = registryTool{tool: tool, session: session}
	}
}

// Capabilities 返回按名称排序的能力列表。
func (r *Registry) Capabilities() []Capability {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Capability, 0, len(r.tools))
	for name, ref := range r.tools {
		out = append(out, Capability{
			Name:        name,
			Description: ref.tool.Description,
			Server:      ref.tool.ServerName,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Has 判断工具名是否存在。
func (r *Registry) Has(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.tools[name]
	return ok
}

// Execute 调用一个 MCP 工具；第二个返回值表示名称是否存在。
func (r *Registry) Execute(ctx context.Context, name string, args map[string]any) (map[string]any, bool, error) {
	r.mu.RLock()
	ref, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	result, err := ref.session.CallTool(ctx, ref.tool.Name, args)
	return result, true, err
}

// Errors 返回连接/握手阶段被跳过的服务器原因。
func (r *Registry) Errors() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.errors...)
}

// Close 关闭所有会话。
func (r *Registry) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	sessions := r.sessions
	r.sessions = nil
	r.tools = make(map[string]registryTool)
	r.mu.Unlock()

	var firstErr error
	for _, session := range sessions {
		if err := session.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (r *Registry) addError(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	r.errors = append(r.errors, err.Error())
	r.mu.Unlock()
}

// ConnectOptions 控制连接门控与握手超时。
type ConnectOptions struct {
	Role   string
	Policy MCPPolicy
	// Timeout 是单台服务器 tools/list 的超时；零值用 MCPRequestTimeoutSeconds。
	Timeout time.Duration
}

// ConnectServers 按配置连接服务器并聚合工具。
//
// 单台失败只记录在 Errors 里，不影响其它服务器。生命周期上下文用
// context.WithoutCancel：请求结束不应该杀掉常驻的 MCP 子进程。
func ConnectServers(ctx context.Context, servers []ServerDef, options ConnectOptions) *Registry {
	registry := NewRegistry()
	role := options.Role
	if role == "" {
		role = MCPRoleEngine
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = time.Duration(MCPRequestTimeoutSeconds * float64(time.Second))
	}
	lifecycle := context.WithoutCancel(ctx)

	for _, server := range servers {
		if err := AssertServerConnectable(server, role, options.Policy); err != nil {
			registry.addError(err)
			continue
		}
		if server.Transport != "" && server.Transport != MCPTransportStdio {
			registry.addError(fmt.Errorf(
				"MCP server %q: transport %q is not implemented", server.Name, server.Transport))
			continue
		}

		session, err := ConnectStdio(lifecycle, server)
		if err != nil {
			registry.addError(err)
			continue
		}
		listCtx, cancel := context.WithTimeout(lifecycle, timeout)
		tools, err := session.ListTools(listCtx)
		cancel()
		if err != nil {
			_ = session.Close()
			registry.addError(err)
			continue
		}
		registry.AddSession(session, tools)
	}
	return registry
}
