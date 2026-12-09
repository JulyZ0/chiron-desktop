package agent

import (
	"strings"
	"sync"
	"time"
)

// 写入声明的常量。对应 write_claim.py:9-11。
const (
	// ClaimDefaultTTLSeconds 是写入声明的存活时间（5 分钟）。
	//
	// 300 秒：比一次典型工具调用长得多。它是兜底——如果进程
	// 崩溃没释放，声明会自动过期，不会永久占住文件。
	ClaimDefaultTTLSeconds = 300.0
)

// FileWriteTools 是会改动文件的工具。
//
// 对应 FILE_WRITE_TOOLS。与 filequeue.go 的 FileMutationTools
// 是同一组，但用途不同：那边做串行化，这边做所有权声明。
var FileWriteTools = map[string]struct{}{
	"write_file":  {},
	"edit_file":   {},
	"delete_file": {},
}

// claimPathKeys 是可能承载路径的参数名。
var claimPathKeys = []string{"path", "file_path", "filepath", "filename", "file", "target"}

// claimEntry 是一条声明。
type claimEntry struct {
	owner   string
	expires float64
}

// WriteClaimer 管理文件写入的所有权声明。
//
// 解决的问题：两个并发任务同时改同一个文件时，后写的会覆盖
// 先写的，而调用方以为两次都成功了。声明让第二个调用**提前失败**，
// 而不是事后才发现冲突。
type WriteClaimer struct {
	mu     sync.Mutex
	claims map[string]claimEntry
	now    func() float64
}

// NewWriteClaimer 返回一个声明管理器。
func NewWriteClaimer() *WriteClaimer {
	return &WriteClaimer{
		claims: map[string]claimEntry{},
		now:    func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
	}
}

// SetClock 注入时钟（测试用）。
func (c *WriteClaimer) SetClock(clock func() float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if clock != nil {
		c.now = clock
	}
}

// pruneLocked 清掉过期的声明。
//
// 调用方必须持有锁。
func (c *WriteClaimer) pruneLocked(now float64) {
	for path, entry := range c.claims {
		if entry.expires <= now {
			delete(c.claims, path)
		}
	}
}

// Claim 尝试占住一个文件的写入权。
//
// 对应 claim。返回 (是否成功, 持有者)。
//
// **空路径或空所有者直接放行**：没有身份就不做限流——
// 这与沙箱配额的 fail-open 同源。硬要拒绝会让所有
// 「不知道自己在哪个会话」的调用失败。
//
// 同一所有者重复声明是允许的（幂等）：那是同一个任务
// 在不同步骤里改同一个文件。
func (c *WriteClaimer) Claim(path, owner string, ttl float64) (bool, string) {
	if c == nil {
		return true, ""
	}

	trimmedPath := strings.TrimSpace(path)
	trimmedOwner := strings.TrimSpace(owner)
	if trimmedPath == "" || trimmedOwner == "" {
		return true, ""
	}

	if ttl <= 0 {
		ttl = ClaimDefaultTTLSeconds
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	c.pruneLocked(now)

	if existing, ok := c.claims[trimmedPath]; ok && existing.owner != trimmedOwner {
		return false, existing.owner
	}

	c.claims[trimmedPath] = claimEntry{owner: trimmedOwner, expires: now + ttl}
	return true, ""
}

// Release 释放一个声明。
//
// 对应 release。**只释放自己的**：传别人的所有者不会生效，
// 否则任何任务都能解掉别人的锁。
func (c *WriteClaimer) Release(path, owner string) {
	if c == nil {
		return
	}

	trimmedPath := strings.TrimSpace(path)
	trimmedOwner := strings.TrimSpace(owner)

	c.mu.Lock()
	defer c.mu.Unlock()

	if existing, ok := c.claims[trimmedPath]; ok && existing.owner == trimmedOwner {
		delete(c.claims, trimmedPath)
	}
}

// ReleaseAll 释放某个所有者的全部声明，返回释放条数。
//
// 对应 release_all。用于任务结束时清理——漏一条就让
// 那个文件在 TTL 内无法被别的任务写。
func (c *WriteClaimer) ReleaseAll(owner string) int {
	if c == nil {
		return 0
	}

	trimmedOwner := strings.TrimSpace(owner)
	if trimmedOwner == "" {
		return 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	released := 0
	for path, entry := range c.claims {
		if entry.owner == trimmedOwner {
			delete(c.claims, path)
			released++
		}
	}
	return released
}

// Reset 清空全部声明。
//
// 对应 reset。只用于测试与进程退出。
func (c *WriteClaimer) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.claims = map[string]claimEntry{}
}

// Size 返回当前声明数。
func (c *WriteClaimer) Size() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.claims)
}

// ClaimPathOf 从工具与参数里取出要声明的路径。
//
// 对应 path_of。**不是写工具就返回空**：读工具不占声明。
func ClaimPathOf(toolName string, params map[string]any) string {
	if _, isWrite := FileWriteTools[toolName]; !isWrite || params == nil {
		return ""
	}

	for _, key := range claimPathKeys {
		if value, ok := params[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
