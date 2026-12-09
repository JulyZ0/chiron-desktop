package ops

// diag.go 迁移 shell-diagnostics.cjs（82 行）。
//
// 两条通道：
//
//	desktop:shell-graphics       → DiagService.Graphics
//	desktop:shell-process-memory → DiagService.ProcessMemory
//
// 这两个方法在 `frontend-vue/src` 里零调用（inventory A3 的 11 个方法之一），
// 但返回面仍然按源实现逐字段对齐，P3 的 shim 一旦接上就能直接用。
//
// ── 与源实现的两处能力落差（inventory G12 的延伸） ───────────────────────────
//
//  1. `shell-graphics`：源实现读的是 `app.getGPUFeatureStatus()`（Chromium 内部特性表）。
//     Wails v3.1.0 的 `pkg/application` 没有 GPU 特性查询 API，WebView2 的
//     `GPUFeatureStatus` 也不对宿主暴露。Go 侧因此固定返回 ok=false + 空 features，
//     但 `disabledBy` 这一项是纯本地的（argv 里的 `--disable-gpu` 与 CHIRON_DISABLE_GPU），
//     照原样实现。
//  2. `shell-process-memory`：源实现读 `app.getAppMetrics()`。Go 侧自己采集进程树
//     （diag_windows.go），进程类型只能按可执行文件名近似映射，见该文件说明。

import (
	"os"
	"strings"
	"unicode/utf8"
)

// GPUFeatureKeys 对应 GPU_FEATURE_KEYS。
var GPUFeatureKeys = []string{
	"gpu_compositing",
	"gpu_device",
	"rasterization",
	"2d_canvas",
	"canvas_oop_rasterization",
	"multiple_raster_threads",
	"webgl",
	"webgl2",
	"video_decode",
	"video_encode",
	"vulkan",
	"opengl",
}

const (
	// MaxStatusLength 对应 MAX_STATUS_LENGTH。
	MaxStatusLength = 64
	// MaxMemoryRows 对应 MAX_MEMORY_ROWS。
	MaxMemoryRows = 11
	// maxKB 对应 `2 ** 31 - 1` 的截断上限。
	maxKB = (1 << 31) - 1
)

// ProcessTypes 对应 PROCESS_TYPES：Chromium 进程类型 → 展示用分类。
var ProcessTypes = map[string]string{
	"Browser":        "browser",
	"Tab":            "renderer",
	"GPU":            "gpu",
	"Utility":        "utility",
	"Zygote":         "utility",
	"Sandbox":        "utility",
	"PepperPlugin":   "utility",
	"NetworkService": "utility",
}

// clampKB 对应 kb()：非有限/非正数归零，超过 int32 上限截断。
func clampKB(value float64) int64 {
	if value != value || value <= 0 { // NaN 或非正
		return 0
	}
	if value > maxKB {
		return maxKB
	}
	return int64(roundHalfUp(value))
}

// roundHalfUp 对应 JS Math.round（.5 向上）。
func roundHalfUp(value float64) float64 {
	if value < 0 {
		return -roundHalfUp(-value)
	}
	floor := float64(int64(value))
	if value-floor >= 0.5 {
		return floor + 1
	}
	return floor
}

// clampStatus 对应 status()：转字符串后截断到 64 个字符。
func clampStatus(value string) string {
	if utf8.RuneCountInString(value) <= MaxStatusLength {
		return value
	}
	runes := []rune(value)
	return string(runes[:MaxStatusLength])
}

// GraphicsReport 对应 graphicsReport 的返回面。
type GraphicsReport struct {
	OK         bool              `json:"ok"`
	Features   map[string]string `json:"features"`
	DisabledBy string            `json:"disabledBy"`
}

// graphicsReport 对应 graphicsReport：
// features 来自平台探测（Wails 下恒为空，见文件头），disabledBy 三态 flag/env/""。
func graphicsReport(argv []string, disableGPUEnv string) GraphicsReport {
	return GraphicsReport{
		OK:         false,
		Features:   map[string]string{},
		DisabledBy: gpuDisabledBy(argv, disableGPUEnv),
	}
}

// gpuDisabledBy 对应 graphicsReport 里的 disabledBy 判定。
func gpuDisabledBy(argv []string, disableGPUEnv string) string {
	for _, argument := range argv {
		if argument == "--disable-gpu" {
			return "flag"
		}
	}
	if strings.TrimSpace(disableGPUEnv) == "1" {
		return "env"
	}
	return ""
}

// ProcessMemoryRow 是 processMemoryRows 的一行。
type ProcessMemoryRow struct {
	Process      string `json:"process"`
	WorkingSetKB int64  `json:"workingSetKB"`
	PrivateKB    int64  `json:"privateKB"`
}

// processMemoryRows 对应 processMemoryRows：取前 11 行，类型未知一律 utility。
func processMemoryRows(metrics []processMetric) []ProcessMemoryRow {
	limit := len(metrics)
	if limit > MaxMemoryRows {
		limit = MaxMemoryRows
	}
	rows := make([]ProcessMemoryRow, 0, limit)
	for index := 0; index < limit; index++ {
		metric := metrics[index]
		kind, ok := ProcessTypes[clampStatus(metric.Type)]
		if !ok {
			kind = "utility"
		}
		rows = append(rows, ProcessMemoryRow{
			Process:      kind,
			WorkingSetKB: clampKB(metric.Memory.WorkingSetSize),
			PrivateKB:    clampKB(metric.Memory.PrivateBytes),
		})
	}
	return rows
}

// ProcessMemoryResult 对应 `desktop:shell-process-memory` 的返回面
// （main.cjs:2511 的 `{ok, rows, reason}`）。
type ProcessMemoryResult struct {
	OK     bool               `json:"ok"`
	Rows   []ProcessMemoryRow `json:"rows"`
	Reason string             `json:"reason,omitempty"`
}

// DiagService 迁移通道 #64/#65。
type DiagService struct {
	env *opsEnv
}

// NewDiagService 构造诊断服务。
func NewDiagService(env *opsEnv) *DiagService { return &DiagService{env: env} }

// ServiceName 覆盖 Wails 服务名。
func (s *DiagService) ServiceName() string { return "OpsDiagnostics" }

// Graphics 对应 `desktop:shell-graphics`（main.cjs:2499）。
func (s *DiagService) Graphics() GraphicsReport {
	return graphicsReport(os.Args, os.Getenv("CHIRON_DISABLE_GPU"))
}

// ProcessMemory 对应 `desktop:shell-process-memory`（main.cjs:2508）。
//
// 采集失败时返回 ok=false + 空 rows + reason，与源实现的 catch 分支一致。
func (s *DiagService) ProcessMemory() ProcessMemoryResult {
	collector := s.env.processMetrics
	if collector == nil {
		return ProcessMemoryResult{OK: false, Rows: []ProcessMemoryRow{}, Reason: "unsupported"}
	}
	metrics, err := collector()
	if err != nil {
		return ProcessMemoryResult{OK: false, Rows: []ProcessMemoryRow{}, Reason: err.Error()}
	}
	rows := processMemoryRows(metrics)
	if rows == nil {
		rows = []ProcessMemoryRow{}
	}
	return ProcessMemoryResult{OK: true, Rows: rows}
}
