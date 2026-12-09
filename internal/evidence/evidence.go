package evidence

import (
	"encoding/json"
	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
	"regexp"
	"sort"
	"strings"
)

type Kind string

const (
	KindRead         Kind = "read"
	KindMutation     Kind = "mutation"
	KindVerification Kind = "verification"
	KindUnknown      Kind = "unknown"
)

type Record struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	Kind       Kind   `json:"kind"`
	OK         bool   `json:"ok"`
	Target     string `json:"target,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

var (
	mutationTools = map[string]struct{}{
		"write_file":  {},
		"edit_file":   {},
		"delete_file": {},
	}
	verifiableTools = map[string]struct{}{
		"shell_exec":     {},
		"execute_python": {},
		"run_code":       {},
	}
	readTools = map[string]struct{}{
		"read_file":            {},
		"ls":                   {},
		"grep_files":           {},
		"search_files":         {},
		"git_status":           {},
		"skill_list":           {},
		"recall":               {},
		"read_tool_result":     {},
		"subagent_list":        {},
		"subagent_result":      {},
		"subagent_rerun":       {},
		"subagent_resume":      {},
		"media_create":         {},
		"remember":             {},
		"skill_run":            {},
		"use_capability":       {},
		"read_subagent_result": {},
	}
)

var verifyPattern = regexp.MustCompile(`(?i)(^|[^a-z0-9_])(` + strings.Join([]string{
	`pytest`, `py\.test`, `python -m pytest`, `python -m unittest`,
	`go test`, `go vet`, `go build`,
	`npm test`, `npm run test`, `npm run build`, `npm run typecheck`, `npm run lint`,
	`pnpm test`, `pnpm build`, `pnpm check`, `yarn test`, `yarn lint`, `bun test`,
	`cargo test`, `cargo check`, `cargo clippy`,
	`mypy`, `ruff check`, `golangci-lint`, `staticcheck`,
	`tsc( --noemit)?`, `tsc --noEmit`, `dotnet test`, `mvn test`, `gradle check`,
	`make test`, `just verify`,
	`eslint`, `prettier --check`, `vitest`, `jest`,
}, `|`) + `)([^a-z0-9_]|$)`)

var (
	commandKeys = []string{"command", "cmd", "code", "script", "source"}
)

type Collector struct {
	order   []string
	calls   map[string]pendingCall
	records []Record
}

type pendingCall struct {
	name string
	args string
}

func NewCollector() *Collector {
	return &Collector{calls: make(map[string]pendingCall)}
}

func (c *Collector) ObserveToolCall(id, name, arguments string) {
	if id == "" {
		return
	}
	if _, seen := c.calls[id]; !seen {
		c.order = append(c.order, id)
	}
	c.calls[id] = pendingCall{name: name, args: arguments}
}

func (c *Collector) ObserveToolResult(id, toolName, content string) {
	call, ok := c.calls[id]
	name := toolName
	if name == "" && ok {
		name = call.name
	}
	args := ""
	if ok {
		args = call.args
	}

	success, detail := resultOutcome(content)
	rec := Record{
		ToolCallID: id,
		ToolName:   name,
		OK:         success,
		Detail:     detail,
	}
	rec.Kind, rec.Target = classify(name, args, success)
	c.records = append(c.records, rec)
}

func (c *Collector) Records() []Record {
	out := make([]Record, len(c.records))
	copy(out, c.records)
	return out
}

func (c *Collector) Mutations() []Record { return c.filter(KindMutation) }

func (c *Collector) Verifications() []Record {
	var out []Record
	for _, r := range c.records {
		if r.Kind == KindVerification && r.OK {
			out = append(out, r)
		}
	}
	return out
}

func (c *Collector) UnverifiedMutations() []Record {
	lastVerifyAt := -1
	for i, r := range c.records {
		if r.Kind == KindVerification && r.OK {
			lastVerifyAt = i
		}
	}
	var out []Record
	for i, r := range c.records {
		if r.Kind == KindMutation && r.OK && i > lastVerifyAt {
			out = append(out, r)
		}
	}
	return out
}

func (c *Collector) filter(k Kind) []Record {
	var out []Record
	for _, r := range c.records {
		if r.Kind == k {
			out = append(out, r)
		}
	}
	return out
}

func classify(name, args string, success bool) (Kind, string) {
	if _, ok := mutationTools[name]; ok {
		return KindMutation, pathArg(args)
	}
	if _, ok := verifiableTools[name]; ok {
		cmd := commandArg(args)
		if IsVerificationCommand(cmd) {
			kind := KindVerification
			if !success {
				return kind, summarizeCommand(cmd)
			}
			return kind, summarizeCommand(cmd)
		}
		return KindUnknown, ""
	}
	if _, ok := readTools[name]; ok {
		return KindRead, ""
	}
	return KindUnknown, ""
}

func resultOutcome(content string) (bool, string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return false, "empty result"
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(content), &obj); err != nil {
		if strings.Contains(content, `"error"`) || strings.HasPrefix(content, "error") {
			return false, truncate(content, 200)
		}
		return true, ""
	}
	if raw, ok := obj["error"]; ok && raw != nil {
		if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
			return false, truncate(s, 200)
		}
	}
	if failed, ok := obj["success"].(bool); ok && !failed {
		return false, "success=false"
	}
	return true, ""
}

func pathArg(args string) string {
	var obj map[string]any
	if err := json.Unmarshal([]byte(args), &obj); err != nil {
		return ""
	}
	for _, k := range []string{"path", "file_path", "filepath", "filename", "file", "target"} {
		if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func commandArg(args string) string {
	var obj map[string]any
	if err := json.Unmarshal([]byte(args), &obj); err != nil {
		return ""
	}
	for _, k := range commandKeys {
		if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func IsVerificationCommand(cmd string) bool {
	return verifyPattern.MatchString(strings.TrimSpace(cmd))
}

func summarizeCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if i := strings.IndexByte(cmd, '\n'); i >= 0 {
		cmd = cmd[:i]
	}
	return truncate(cmd, 160)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return textlimit.Bytes(s, n) + "…"
}

func SortByTool(rs []Record) []Record {
	out := make([]Record, len(rs))
	copy(out, rs)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ToolName < out[j].ToolName })
	return out
}
