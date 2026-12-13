package isolation

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// SandboxRunOptions 是一次沙盒执行的输入。
//
// 上层（executor 的 execute_command、chiron-sandbox 的 LocalRunner）只填这一份
// 结构，具体用哪一档隔离由 ResolveLevel 决定；调用方不需要知道 AppContainer
// 和受限令牌的差异。
type SandboxRunOptions struct {
	Argv       []string
	Cwd        string
	Env        map[string]string
	Timeout    time.Duration
	MaxOutput  int
	Level      Level
	AllowWrite []string
	Limits     ResourceLimits
}

// SandboxRunResult 是沙盒执行的结果。SpawnError 非空表示命令根本没有跑起来；
// Degraded 记录实际级别弱于请求级别的原因，上层要原样展示给用户。
type SandboxRunResult struct {
	ExitCode   *int     `json:"exit_code"`
	Stdout     string   `json:"stdout"`
	Stderr     string   `json:"stderr"`
	PID        int      `json:"pid"`
	Level      Level    `json:"level"`
	Degraded   []string `json:"degraded,omitempty"`
	SpawnError string   `json:"spawn_error,omitempty"`
	// Network 是实际生效的网络策略：container 默认不授予 internetClient，
	// 因此是 denied；low_il/job 不隔离网络，标记为 not_enforced。
	Network string `json:"network,omitempty"`
}

// Started 表示进程确实启动过（即使随后失败）。
func (r SandboxRunResult) Started() bool {
	return r.SpawnError == ""
}

// envMapToSlice 把环境变量按 key 排序后转成 KEY=VALUE，保证跨平台稳定。
func envMapToSlice(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}

// truncateText 保留头尾各一半，并在中间标出被截掉的字节数。
func truncateText(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	head := limit / 2
	tail := limit - head
	return text[:head] +
		fmt.Sprintf("\n... [%d bytes truncated] ...\n", len(text)-head-tail) +
		text[len(text)-tail:]
}

// environFromOS 返回当前进程环境；RunSandboxed 的 Env 为 nil 时用它继承，
// 避免把「未指定」解释成「空环境」。
func environFromOS() map[string]string {
	out := make(map[string]string, 64)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}
