package ops

// diag_test.go：诊断快照字段与进程内存行的映射/截断口径。

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestGraphicsReportFields(t *testing.T) {
	// 源实现的返回面：{ok, features, disabledBy}。Wails 下 ok 恒为 false
	// （没有 GPU 特性查询 API，见 diag.go 文件头），但字段一个都不能少。
	report := graphicsReport(nil, "")
	if report.OK {
		t.Fatal("Wails 下拿不到 GPU 特性，ok 必须是 false")
	}
	if report.Features == nil {
		t.Fatal("features 必须是空对象而不是 null（前端会 Object.hasOwn 遍历）")
	}

	if got := graphicsReport([]string{"chiron.exe", "--disable-gpu"}, "").DisabledBy; got != "flag" {
		t.Fatalf("命令行带 --disable-gpu 时应为 flag：%q", got)
	}
	if got := graphicsReport(nil, "1").DisabledBy; got != "env" {
		t.Fatalf("CHIRON_DISABLE_GPU=1 时应为 env：%q", got)
	}
	if got := graphicsReport(nil, "0").DisabledBy; got != "" {
		t.Fatalf("未禁用时应为空串：%q", got)
	}
	// flag 优先于 env（源实现的判定顺序）。
	if got := graphicsReport([]string{"--disable-gpu"}, "1").DisabledBy; got != "flag" {
		t.Fatalf("flag 应优先于 env：%q", got)
	}

	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("反序列化失败：%v", err)
	}
	for _, key := range []string{"ok", "features", "disabledBy"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("快照缺少字段 %s：%s", key, encoded)
		}
	}
}

func TestGraphicsFeatureKeysParity(t *testing.T) {
	// 键表必须与 shell-diagnostics.cjs:3-16 一致（顺序也保持）。
	want := []string{
		"gpu_compositing", "gpu_device", "rasterization", "2d_canvas",
		"canvas_oop_rasterization", "multiple_raster_threads", "webgl", "webgl2",
		"video_decode", "video_encode", "vulkan", "opengl",
	}
	if len(GPUFeatureKeys) != len(want) {
		t.Fatalf("GPU_FEATURE_KEYS 数量不对：%d", len(GPUFeatureKeys))
	}
	for index, key := range want {
		if GPUFeatureKeys[index] != key {
			t.Fatalf("第 %d 个键应为 %s，得到 %s", index, key, GPUFeatureKeys[index])
		}
	}
}

func TestProcessMemoryRows(t *testing.T) {
	metrics := []processMetric{
		{Type: "Browser", Memory: processMemInfo{WorkingSetSize: 1024, PrivateBytes: 512}},
		{Type: "Tab", Memory: processMemInfo{WorkingSetSize: 2048, PrivateBytes: 1024}},
		{Type: "GPU", Memory: processMemInfo{WorkingSetSize: 100, PrivateBytes: 50}},
		{Type: "Zygote", Memory: processMemInfo{WorkingSetSize: 10, PrivateBytes: 5}},
		{Type: "Unknown", Memory: processMemInfo{WorkingSetSize: 1, PrivateBytes: 1}},
		{Type: "Browser", Memory: processMemInfo{WorkingSetSize: -5, PrivateBytes: 0}},
	}
	rows := processMemoryRows(metrics)
	if len(rows) != len(metrics) {
		t.Fatalf("行数不对：%d", len(rows))
	}
	wantProcess := []string{"browser", "renderer", "gpu", "utility", "utility", "browser"}
	for index, want := range wantProcess {
		if rows[index].Process != want {
			t.Fatalf("第 %d 行的 process 应为 %s，得到 %s", index, want, rows[index].Process)
		}
	}
	if rows[0].WorkingSetKB != 1024 || rows[0].PrivateKB != 512 {
		t.Fatalf("KB 直传不对：%+v", rows[0])
	}
	// 非正数归零（源实现 kb() 的口径）。
	if rows[5].WorkingSetKB != 0 || rows[5].PrivateKB != 0 {
		t.Fatalf("非正数应归零：%+v", rows[5])
	}

	// 超过 11 行要截断。
	many := make([]processMetric, 0, 20)
	for index := 0; index < 20; index++ {
		many = append(many, processMetric{Type: "Utility"})
	}
	if got := len(processMemoryRows(many)); got != MaxMemoryRows {
		t.Fatalf("行数应截断到 %d，得到 %d", MaxMemoryRows, got)
	}
	if len(processMemoryRows(nil)) != 0 {
		t.Fatal("空输入应返回零行")
	}
}

func TestProcessMemoryClamp(t *testing.T) {
	if got := clampKB(float64(1 << 40)); got != maxKB {
		t.Fatalf("超大值应截断到 %d，得到 %d", maxKB, got)
	}
	if got := clampKB(1.5); got != 2 { // JS Math.round(.5) 向上
		t.Fatalf("四舍五入不对：%d", got)
	}
	if got := clampKB(1.4); got != 1 {
		t.Fatalf("四舍五入不对：%d", got)
	}
	if got := clampStatus(string(make([]byte, 0))); got != "" {
		t.Fatal("空串应原样返回")
	}
	long := ""
	for index := 0; index < 100; index++ {
		long += "a"
	}
	if len(clampStatus(long)) != MaxStatusLength {
		t.Fatalf("超长状态应截断到 %d", MaxStatusLength)
	}
}

func TestProcessMemoryJSONFields(t *testing.T) {
	result := ProcessMemoryResult{
		OK:   true,
		Rows: []ProcessMemoryRow{{Process: "browser", WorkingSetKB: 10, PrivateKB: 5}},
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	var decoded struct {
		OK   bool `json:"ok"`
		Rows []struct {
			Process      string `json:"process"`
			WorkingSetKB int64  `json:"workingSetKB"`
			PrivateKB    int64  `json:"privateKB"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("字段名与前端契约不一致：%s", encoded)
	}
	if !decoded.OK || len(decoded.Rows) != 1 || decoded.Rows[0].WorkingSetKB != 10 {
		t.Fatalf("快照内容不对：%s", encoded)
	}
}

func TestDiagServiceProcessMemory(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	env.processMetrics = func() ([]processMetric, error) {
		return []processMetric{{Type: "Browser", Memory: processMemInfo{WorkingSetSize: 4096, PrivateBytes: 2048}}}, nil
	}
	result := NewDiagService(env).ProcessMemory()
	if !result.OK || len(result.Rows) != 1 || result.Rows[0].WorkingSetKB != 4096 {
		t.Fatalf("采集成功时字段不对：%+v", result)
	}

	env.processMetrics = func() ([]processMetric, error) { return nil, errors.New("boom") }
	failed := NewDiagService(env).ProcessMemory()
	if failed.OK || failed.Reason != "boom" || failed.Rows == nil {
		t.Fatalf("采集失败应返回 ok=false + 空 rows + reason：%+v", failed)
	}

	env.processMetrics = nil
	unsupported := NewDiagService(env).ProcessMemory()
	if unsupported.OK || unsupported.Reason != "unsupported" {
		t.Fatalf("没有采集器时应报 unsupported：%+v", unsupported)
	}
}

func TestDiagServiceGraphicsUsesProcessEnv(t *testing.T) {
	env := newTestEnv(t, "1.0.0", true)
	t.Setenv("CHIRON_DISABLE_GPU", "1")
	report := NewDiagService(env).Graphics()
	// os.Args 里通常没有 --disable-gpu，因此命中 env 分支。
	if report.DisabledBy == "" {
		t.Fatalf("CHIRON_DISABLE_GPU=1 时应给出 disabledBy：%+v", report)
	}
}
