// Package commands 是 python-engine/app/commands 的 Go 对等实现。
//
// 目前只覆盖 registry.py 的注册表与解析；builtins.py 依赖 app.tools.context
// （SCC-5 成员），等 tools 那侧有 Go 实现再接。
package commands

import (
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Handler 是一条命令的实现。
//
// args 是 `/name` 之后的原文（未 trim），ctx 可能为 nil——源实现的
// handler 签名也是 `(args, ctx|None)`，多数命令不用 ctx。
type Handler func(args string, ctx *CommandContext) (string, error)

// CommandDef 是一条命令的定义。对应 registry.py:9。
type CommandDef struct {
	Name        string
	Description string
	Handler     Handler
}

// CommandContext 是命令执行时的会话上下文。对应 registry.py:17。
//
// 字段与源实现一一对应。History 用有序切片而不是 map：命令要按顺序看对话。
type CommandContext struct {
	History      []map[string]string
	Model        string
	Temperature  float64
	SystemPrompt string
	Metadata     map[string]any
}

// NewCommandContext 返回带默认温度的上下文（源实现的默认值是 0.7）。
func NewCommandContext() *CommandContext {
	return &CommandContext{Temperature: 0.7}
}

// Registry 是命令注册表。对应 registry.py:26。
type Registry struct {
	mu       sync.RWMutex
	commands map[string]CommandDef
}

// NewRegistry 返回空注册表。
func NewRegistry() *Registry {
	return &Registry{commands: map[string]CommandDef{}}
}

// DefaultRegistry 是进程级默认注册表。对应 registry.py:54 的模块级 registry。
var DefaultRegistry = NewRegistry()

// Register 注册（或覆盖）一条命令。
//
// 同名覆盖而不是报错：源实现直接赋值，热重载插件时会重复注册，
// 报错会让重载失败。
func (r *Registry) Register(name, description string, handler Handler) {
	if name == "" || handler == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands[name] = CommandDef{Name: name, Description: description, Handler: handler}
}

// Get 按名字取命令。
func (r *Registry) Get(name string) (CommandDef, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cmd, ok := r.commands[name]
	return cmd, ok
}

// List 按名字排序返回全部命令。
//
// 排序是必须的：`/help` 的输出顺序不能随 map 迭代顺序变。
func (r *Registry) List() []CommandDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]CommandDef, 0, len(r.commands))
	for _, cmd := range r.commands {
		out = append(out, cmd)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Len 返回已注册的命令数。
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.commands)
}

// ParseCommand 把 `/name args...` 拆成名字与参数。
//
// 对应 registry.py:41 的 parse。三条规则：
//   - 去掉首尾空白与开头的 `/`
//   - 只按**第一个**空白切分（参数里可以有空格）
//   - 没有参数时返回空串而不是缺省
//
// 注意用 `strings.IndexFunc(unicode.IsSpace)` 而不是 `strings.Fields`：
// 后者会把所有空白都切掉，`/echo   a   b` 的参数会变成 "a b" 而不是 "a   b"。
func ParseCommand(raw string) (name, args string) {
	stripped := strings.TrimSpace(raw)
	stripped = strings.TrimPrefix(stripped, "/")
	if stripped == "" {
		return "", ""
	}
	idx := strings.IndexFunc(stripped, unicode.IsSpace)
	if idx < 0 {
		return stripped, ""
	}
	return stripped[:idx], strings.TrimLeftFunc(stripped[idx:], unicode.IsSpace)
}

// Execute 解析并执行一条命令，返回给用户的文本。
//
// 对应 registry.py:47。未知命令返回一句可执行的提示而不是错误：
// 命令是用户输入的，打错字不该走异常路径。
func (r *Registry) Execute(raw string, ctx *CommandContext) string {
	name, args := ParseCommand(raw)
	cmd, ok := r.Get(name)
	if !ok {
		return "Unknown command: /" + name + ". Type /help for available commands."
	}
	output, err := cmd.Handler(args, ctx)
	if err != nil {
		// 处理函数出错时把原因原样返回：命令的返回值就是给用户看的文本。
		return err.Error()
	}
	return output
}
