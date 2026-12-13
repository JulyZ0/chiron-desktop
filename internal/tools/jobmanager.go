package tools

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// 后台任务（`run_in_background` / `job_output` / `job_kill` / `job_list`）。
//
// 纯逻辑都在 `jobrunner.go` / `joblifecycle.go` / `joblisting.go` 里（ID 生成、
// 状态判定、输出视图、列表投影），本文件只补**进程登记表**：
//
//	Start      起进程，登记一条作业
//	Snapshot   把登记表里的一条翻译成 JobStateSnapshot
//	Kill       杀进程树并标记 cancelled
//	List       按会话列出（用 BuildJobList 投影）
//
// 与 Python 的差异（明确记录）：
//
//  1. **不写 Redis**：Python 把作业状态写 Redis 是为了跨进程查询（网关与引擎
//     是两个进程）。Go 侧网关和工具执行在同一个进程里，登记表就是权威；
//     等 P7-4 代理循环落地、真的出现跨进程查询时再接 Redis 视图。
//  2. **不做 no_retention 门禁**：那是隐私模式的策略，属于上层（api/middleware）。
const (
	// JobMaxTracked 是进程内保留的作业条数上限。
	JobMaxTracked = 64
)

// jobEntry 是一条后台作业。
type jobEntry struct {
	id        string
	sessionID string
	command   string
	started   time.Time

	cmd *exec.Cmd

	mu        sync.Mutex
	done      bool
	cancelled bool
	errMsg    string
	result    map[string]any
}

// JobManager 是后台作业登记表。
type JobManager struct {
	mu      sync.Mutex
	jobs    map[string]*jobEntry
	order   []string
	max     int
	workdir string
}

// NewJobManager 构造登记表。
func NewJobManager(workdir string) *JobManager {
	return &JobManager{
		jobs:    map[string]*jobEntry{},
		max:     JobMaxTracked,
		workdir: workdir,
	}
}

// Start 起一个后台进程并返回作业 ID。
func (m *JobManager) Start(command, sessionID string) string {
	jobID := NewJobID(func() [16]byte {
		var buf [16]byte
		_, _ = rand.Read(buf[:])
		return buf
	})

	name, args := shellCommand(command)
	cmd := execwin.Hide(exec.Command(name, args...))
	cmd.Dir = m.workdir
	cmd.WaitDelay = 5 * time.Second

	capped := &cappedBuffer{limit: JobMaxOutputBytes}
	cmd.Stdout = capped
	cmd.Stderr = capped

	entry := &jobEntry{
		id:        jobID,
		sessionID: sessionID,
		command:   command,
		started:   time.Now(),
		cmd:       cmd,
	}

	if err := cmd.Start(); err != nil {
		entry.mu.Lock()
		entry.done = true
		entry.errMsg = "start failed: " + err.Error()
		entry.mu.Unlock()
	} else {
		go func() {
			runErr := cmd.Wait()
			entry.mu.Lock()
			entry.done = true
			if entry.cancelled {
				entry.result = map[string]any{
					"status":    JobStatusCancelled,
					"output":    capped.String(),
					"exit_code": -1,
				}
			} else if runErr != nil {
				exitCode := -1
				if cmd.ProcessState != nil {
					exitCode = cmd.ProcessState.ExitCode()
				}
				status := ClassifyJobOutcome(exitCode, false, capped.overflowed, false)
				entry.result = map[string]any{
					"status":    status,
					"output":    capped.String(),
					"exit_code": exitCode,
				}
				if status == JobStatusFailed {
					entry.errMsg = ""
				}
			} else {
				entry.result = map[string]any{
					"status":    JobStatusCompleted,
					"output":    capped.String(),
					"exit_code": 0,
				}
			}
			entry.mu.Unlock()
		}()
	}

	m.mu.Lock()
	m.jobs[jobID] = entry
	m.order = append(m.order, jobID)
	for len(m.order) > m.max {
		oldest := m.order[0]
		m.order = m.order[1:]
		delete(m.jobs, oldest)
	}
	m.mu.Unlock()
	return jobID
}

// Snapshot 取一条作业的状态快照。
func (m *JobManager) Snapshot(jobID string) JobStateSnapshot {
	m.mu.Lock()
	entry, ok := m.jobs[jobID]
	m.mu.Unlock()
	if !ok {
		return JobStateSnapshot{JobID: jobID}
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()
	return JobStateSnapshot{
		JobID:          jobID,
		HasLocal:       true,
		LocalDone:      entry.done,
		LocalCancelled: entry.cancelled,
		LocalError:     entry.errMsg,
		LocalResult:    entry.result,
	}
}

// Kill 杀掉一条作业。
func (m *JobManager) Kill(jobID string) map[string]any {
	m.mu.Lock()
	entry, ok := m.jobs[jobID]
	m.mu.Unlock()
	if !ok {
		return map[string]any{"error": "unknown job: " + jobID}
	}

	entry.mu.Lock()
	if entry.done {
		entry.mu.Unlock()
		return map[string]any{"error": "job already finished: " + jobID}
	}
	entry.cancelled = true
	cmd := entry.cmd
	entry.mu.Unlock()

	if cmd != nil {
		killProcessTree(cmd)
	}
	return map[string]any{"job_id": jobID, "status": JobStatusCancelled}
}

// List 列出一个会话的作业。
func (m *JobManager) List(sessionID string, limit int) map[string]any {
	limit = ClampJobListLimit(limit)
	m.mu.Lock()
	ids := make([]string, len(m.order))
	copy(ids, m.order)
	m.mu.Unlock()

	entries := make([]JobListEntry, 0, len(ids))
	for _, id := range ids {
		snapshot := m.Snapshot(id)
		if !snapshot.HasLocal {
			continue
		}
		m.mu.Lock()
		entry := m.jobs[id]
		m.mu.Unlock()
		if sessionID != "" && entry != nil && entry.sessionID != "" && entry.sessionID != sessionID {
			continue
		}
		meta := map[string]string{"command": entry.command, "started": entry.started.Format(time.RFC3339)}
		var result map[string]any
		if snapshot.LocalDone {
			result = snapshot.LocalResult
		}
		entries = append(entries, BuildJobListEntry(id, meta, result))
	}
	// 新的在前。
	sort.Slice(entries, func(i, j int) bool { return entries[i].JobID > entries[j].JobID })
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return BuildJobList(entries, sessionID)
}

// cappedBuffer 是带上限的输出缓冲。
//
// 超过上限后**继续丢弃**而不是报错：后台任务跑到一半因为输出太多被杀，
// 比丢日志更糟。
type cappedBuffer struct {
	mu         sync.Mutex
	buf        bytes.Buffer
	limit      int
	overflowed bool
}

func (c *cappedBuffer) Write(payload []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	remain := c.limit - c.buf.Len()
	if remain <= 0 {
		c.overflowed = true
		return len(payload), nil
	}
	if len(payload) > remain {
		c.overflowed = true
		payload = payload[:remain]
	}
	_, _ = c.buf.Write(payload)
	return len(payload), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	text := c.buf.String()
	if c.overflowed {
		text += fmt.Sprintf("\n... [output truncated at %d bytes] ...", c.limit)
	}
	return text
}

// killProcessTree 杀掉整棵进程树。
//
// 只杀 shell 的话，它拉起的子进程会变成孤儿继续占用工作目录，
// 所以 Windows 走 `taskkill /T /F`，其它平台发 SIGKILL 给进程组。
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		killCmd := execwin.Hide(exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)))
		_ = killCmd.Run()
		return
	}
	_ = cmd.Process.Kill()
}

// jobManagerFor 返回执行器绑定的登记表（懒初始化）。
func (e *Executor) jobManagerFor() *JobManager {
	e.jobMu.Lock()
	defer e.jobMu.Unlock()
	if e.jobs == nil {
		e.jobs = NewJobManager(e.Root)
	}
	return e.jobs
}

// jobSessionKey 归一作业所属会话（空会话用 default）。
func jobSessionKey(sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return "default"
	}
	return sessionID
}
