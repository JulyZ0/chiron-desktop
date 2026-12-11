//go:build windows

package ops

// diag_windows.go 是 `desktop:shell-process-memory` 的进程采集实现（Windows）。
//
// inventory G12 的处置：Electron 用 `app.getAppMetrics()` 拿 Chromium 的 ProcessMetric
// （每个子进程的类型 + workingSetSize/privateBytes，单位 KB）。Wails 没有这层 API，
// 这里用 Toolhelp32 快照 + psapi!GetProcessMemoryInfo 自己采：
//
//   - 范围：本进程 + 它的全部后代（Toolhelp32 里按 ParentProcessID 反查闭包），父在前；
//   - 类型：本进程 → "Browser"；WebView2 宿主进程（msedgewebview2.exe）→ "Tab"；
//     其余子进程 → "Utility"。这条映射是**近似**：Electron 的类型来自 Chromium 内部
//     的进程角色（GPU/Utility/Renderer 由命令行 --type= 决定），Go 侧读不到那条命令行，
//     因此只看映像名。行数上限、KB 口径、未知类型兜底都与 shell-diagnostics.cjs 对齐；
//   - 单位：Windows 计数器是字节，Electron 报 KB，这里除以 1024；
//   - 私有内存取 PagefileUsage（提交量），与 Chromium 的 privateBytes 同义。

import (
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modpsapi                 = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfo = modpsapi.NewProc("GetProcessMemoryInfo")
)

// processMemoryCounters 对应 Win32 的 PROCESS_MEMORY_COUNTERS
// （首两个字段是 DWORD，其余是 SIZE_T；am64 下共 72 字节）。
type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

// snapshotEntry 是 Toolhelp32 快照的一行。
type snapshotEntry struct {
	pid    uint32
	parent uint32
	name   string
}

// collectProcessMetrics 采集本进程树的进程内存行。
func collectProcessMetrics() ([]processMetric, error) {
	entries, err := snapshotProcesses()
	if err != nil {
		return nil, err
	}
	names := make(map[uint32]string, len(entries))
	for _, entry := range entries {
		names[entry.pid] = entry.name
	}
	tree := processTree(os.Getpid(), entries)
	metrics := make([]processMetric, 0, len(tree))
	for _, pid := range tree {
		// #nosec G115 —— pid 来自 snapshotEntry（uint32），转回 uint32 不会溢出。
		workingSet, private, memoryErr := processMemory(uint32(pid))
		if memoryErr != nil {
			// 拿不到就跳过：Electron 也不会给出无权限进程的行。
			continue
		}
		metrics = append(metrics, processMetric{
			Type: classifyProcess(pid, names),
			Memory: processMemInfo{
				WorkingSetSize: float64(workingSet) / 1024,
				PrivateBytes:   float64(private) / 1024,
			},
		})
	}
	if len(metrics) > MaxMemoryRows {
		metrics = metrics[:MaxMemoryRows]
	}
	return metrics, nil
}

// snapshotProcesses 取全系统进程快照（pid / 父 pid / 映像名）。
func snapshotProcesses() ([]snapshotEntry, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()

	entries := make([]snapshotEntry, 0, 64)
	entry := &windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(*entry))
	if err := windows.Process32First(snapshot, entry); err != nil {
		return nil, err
	}
	for {
		entries = append(entries, snapshotEntry{
			pid:    entry.ProcessID,
			parent: entry.ParentProcessID,
			name:   strings.ToLower(windows.UTF16ToString(entry.ExeFile[:])),
		})
		if err := windows.Process32Next(snapshot, entry); err != nil {
			break
		}
	}
	return entries, nil
}

// processTree 返回 root 及其全部后代（广度优先，父在前，保证首行是本进程）。
func processTree(root int, entries []snapshotEntry) []int {
	children := make(map[uint32][]uint32, len(entries))
	for _, entry := range entries {
		children[entry.parent] = append(children[entry.parent], entry.pid)
	}
	// #nosec G115 —— root 是 os.Getpid()，Windows PID 为 DWORD（uint32）。
	queue := []uint32{uint32(root)}
	// #nosec G115 —— 同上。
	seen := map[uint32]bool{uint32(root): true}
	out := make([]int, 0, 8)
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		out = append(out, int(current))
		for _, child := range children[current] {
			if seen[child] {
				continue
			}
			seen[child] = true
			queue = append(queue, child)
		}
	}
	return out
}

// classifyProcess 把 pid 映射成 Chromium 风格的进程类型名（见文件头的近似说明）。
func classifyProcess(pid int, names map[uint32]string) string {
	if pid == os.Getpid() {
		return "Browser"
	}
	// #nosec G115 —— pid 来自 processTree，其值域来自 uint32。
	if strings.HasPrefix(strings.ToLower(names[uint32(pid)]), "msedgewebview2") {
		return "Tab"
	}
	return "Utility"
}

// processMemory 返回 working set 与 private commit（字节）。
func processMemory(pid uint32) (uint64, uint64, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	counters := processMemoryCounters{}
	counters.cb = uint32(unsafe.Sizeof(counters))
	result, _, callErr := procGetProcessMemoryInfo.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&counters)),
		uintptr(counters.cb),
	)
	if result == 0 {
		return 0, 0, callErr
	}
	return uint64(counters.workingSetSize), uint64(counters.pagefileUsage), nil
}
