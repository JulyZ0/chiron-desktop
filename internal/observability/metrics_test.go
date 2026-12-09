package observability

import (
	"strings"
	"testing"
)

func TestMetricCatalogueSize(t *testing.T) {
	// 47 条定义
	if len(MetricCatalogue) != 47 {
		t.Fatalf("应有 47 条，实际 %d", len(MetricCatalogue))
	}

	counts := map[MetricKind]int{}
	for _, definition := range MetricCatalogue {
		counts[definition.Kind]++
	}
	// 实际分布：29 + 13 + 4 + 1 = 47（第一版我手算成 30/12，测试纠正）
	if counts[MetricCounter] != 29 {
		t.Errorf("counter 应有 29 条：%d", counts[MetricCounter])
	}
	if counts[MetricGauge] != 13 {
		t.Errorf("gauge 应有 13 条：%d", counts[MetricGauge])
	}
	if counts[MetricHistogram] != 4 {
		t.Errorf("histogram 应有 4 条：%d", counts[MetricHistogram])
	}
	if counts[MetricInfo] != 1 {
		t.Errorf("info 应有 1 条：%d", counts[MetricInfo])
	}
}

// 目录必须自洽。
func TestValidateCatalogue(t *testing.T) {
	problems := ValidateCatalogue()

	if len(problems) != 0 {
		t.Fatalf("目录不该有问题：%v", problems)
	}
}

// 声明顺序稳定（影响 /metrics 输出顺序）。
func TestMetricCatalogueOrder(t *testing.T) {
	names := MetricNames()

	if names[0] != "http_requests_total" {
		t.Fatalf("第一条不对：%q", names[0])
	}
	if names[len(names)-1] != "process_threads" {
		t.Fatalf("最后一条不对：%q", names[len(names)-1])
	}
	// 引擎信息在进程指标之前
	infoIndex := -1
	cpuIndex := -1
	for index, name := range names {
		if name == "engine" {
			infoIndex = index
		}
		if name == "process_cpu_percent" {
			cpuIndex = index
		}
	}
	if infoIndex < 0 || cpuIndex < 0 || infoIndex > cpuIndex {
		t.Fatalf("顺序不对：info=%d cpu=%d", infoIndex, cpuIndex)
	}
}

// ---------- 目录查询 ----------

func TestLookupMetric(t *testing.T) {
	// 按名字
	definition, ok := LookupMetric("http_requests_total")
	if !ok {
		t.Fatal("应找到")
	}
	if definition.VarName != "HTTP_REQUESTS" {
		t.Fatalf("变量名不对：%q", definition.VarName)
	}
	if definition.Kind != MetricCounter {
		t.Fatalf("类型不对：%q", definition.Kind)
	}
	if len(definition.Labels) != 3 {
		t.Fatalf("标签不对：%v", definition.Labels)
	}

	// 按变量名
	definition, ok = LookupMetricByVar("LLM_CIRCUIT_STATE")
	if !ok {
		t.Fatal("应找到")
	}
	if definition.Name != "llm_circuit_breaker_state" {
		t.Fatalf("名字不对：%q", definition.Name)
	}

	// 不存在
	if _, ok := LookupMetric("nope"); ok {
		t.Fatal("不该找到")
	}
	if _, ok := LookupMetricByVar("NOPE"); ok {
		t.Fatal("不该找到")
	}
}

// **直方图必须有桶**。
func TestHistogramBuckets(t *testing.T) {
	histograms := MetricsByKind(MetricHistogram)

	if len(histograms) != 4 {
		t.Fatalf("应有 4 个：%d", len(histograms))
	}
	for _, definition := range histograms {
		if len(definition.Buckets) == 0 {
			t.Errorf("%s 缺桶", definition.Name)
		}
		// 严格递增
		for index := 1; index < len(definition.Buckets); index++ {
			if definition.Buckets[index] <= definition.Buckets[index-1] {
				t.Errorf("%s 桶未递增：%v", definition.Name, definition.Buckets)
			}
		}
	}
}

// **具体桶值**（与仪表盘契约）。
func TestHistogramBucketValues(t *testing.T) {
	// HTTP 到 10 秒
	httpDef, _ := LookupMetric("http_request_duration_seconds")
	if len(httpDef.Buckets) != 9 {
		t.Fatalf("HTTP 应有 9 个桶：%v", httpDef.Buckets)
	}
	if httpDef.Buckets[0] != 0.01 || httpDef.Buckets[8] != 10.0 {
		t.Fatalf("HTTP 桶边界不对：%v", httpDef.Buckets)
	}

	// LLM 到 30 秒
	llmDef, _ := LookupMetric("llm_request_duration_seconds")
	if len(llmDef.Buckets) != 7 || llmDef.Buckets[6] != 30.0 {
		t.Fatalf("LLM 桶不对：%v", llmDef.Buckets)
	}

	// 队列到 60 秒
	queueDef, _ := LookupMetric("queue_processing_duration_seconds")
	if len(queueDef.Buckets) != 7 || queueDef.Buckets[6] != 60.0 {
		t.Fatalf("队列桶不对：%v", queueDef.Buckets)
	}

	// **在途预留到 200 万**
	projectionDef, _ := LookupMetric("subagent_line_projection_tokens")
	if len(projectionDef.Buckets) != 9 {
		t.Fatalf("预留桶不对：%v", projectionDef.Buckets)
	}
	if projectionDef.Buckets[8] != 2000000 {
		t.Fatalf("末桶应是 200 万：%v", projectionDef.Buckets[8])
	}
}

// **在途预留直方图带 outcome 标签**。
func TestProjectionTokensLabels(t *testing.T) {
	definition, ok := LookupMetric("subagent_line_projection_tokens")
	if !ok {
		t.Fatal("应找到")
	}
	if len(definition.Labels) != 1 || definition.Labels[0] != "outcome" {
		t.Fatalf("标签不对：%v", definition.Labels)
	}
}

// **LLM_CACHE_MISSES 无标签**（唯一一个无标签的 LLM 指标）。
func TestLLMCacheMissesNoLabels(t *testing.T) {
	definition, ok := LookupMetric("llm_cache_misses_total")
	if !ok {
		t.Fatal("应找到")
	}
	if len(definition.Labels) != 0 {
		t.Fatalf("不该有标签：%v", definition.Labels)
	}
}

// 引擎信息是 Info 类型且无标签。
func TestEngineInfoMetric(t *testing.T) {
	definition, ok := LookupMetric("engine")
	if !ok {
		t.Fatal("应找到")
	}
	if definition.Kind != MetricInfo {
		t.Fatalf("应是 info：%q", definition.Kind)
	}
	if len(definition.Labels) != 0 {
		t.Fatalf("不该有标签：%v", definition.Labels)
	}
}

func TestMetricsByKind(t *testing.T) {
	infos := MetricsByKind(MetricInfo)
	if len(infos) != 1 || infos[0].Name != "engine" {
		t.Fatalf("info 不对：%v", infos)
	}

	counters := MetricsByKind(MetricCounter)
	if len(counters) != 29 {
		t.Fatalf("counter 数不对：%d", len(counters))
	}
	for _, definition := range counters {
		if definition.Kind != MetricCounter {
			t.Fatalf("%s 类型不对", definition.Name)
		}
	}
}

func TestHistogramNames(t *testing.T) {
	names := HistogramNames()

	if len(names) != 4 {
		t.Fatalf("应有 4 个：%v", names)
	}
	joined := strings.Join(names, ",")
	for _, expected := range []string{
		"http_request_duration_seconds",
		"llm_request_duration_seconds",
		"queue_processing_duration_seconds",
		"subagent_line_projection_tokens",
	} {
		if !strings.Contains(joined, expected) {
			t.Errorf("缺 %q：%v", expected, names)
		}
	}
}

// ---------- 进程指标采集 ----------

// recordingSink 记录写入。
type recordingSink struct {
	values map[string]float64
}

func newRecordingSink() *recordingSink {
	return &recordingSink{values: map[string]float64{}}
}

func (s *recordingSink) SetGauge(name string, value float64) {
	s.values[name] = value
}

func TestRecordProcessMetrics(t *testing.T) {
	sink := newRecordingSink()

	probe := func() (float64, int64, int64, int, error) {
		return 12.5, 1024 * 1024, 2048 * 1024, 42, nil
	}

	RecordProcessMetrics(probe, sink)

	if sink.values["process_cpu_percent"] != 12.5 {
		t.Fatalf("CPU 不对：%v", sink.values)
	}
	if sink.values["process_memory_rss_bytes"] != 1024*1024 {
		t.Fatalf("RSS 不对：%v", sink.values)
	}
	if sink.values["process_memory_vms_bytes"] != 2048*1024 {
		t.Fatalf("VMS 不对：%v", sink.values)
	}
	if sink.values["process_threads"] != 42 {
		t.Fatalf("线程数不对：%v", sink.values)
	}
}

// **采集失败一律吞掉**。
func TestRecordProcessMetricsSwallowsError(t *testing.T) {
	sink := newRecordingSink()

	probe := func() (float64, int64, int64, int, error) {
		return 0, 0, 0, 0, errTest
	}

	// 不该 panic，也不该写入任何值
	RecordProcessMetrics(probe, sink)

	if len(sink.values) != 0 {
		t.Fatalf("不该写入：%v", sink.values)
	}
}

// nil 参数安全。
func TestRecordProcessMetricsNil(t *testing.T) {
	sink := newRecordingSink()

	RecordProcessMetrics(nil, sink)
	if len(sink.values) != 0 {
		t.Fatalf("不该写入：%v", sink.values)
	}

	// sink 为 nil 也不该 panic
	RecordProcessMetrics(func() (float64, int64, int64, int, error) {
		return 1, 2, 3, 4, nil
	}, nil)
}

// 默认探针可用且不返回错误。
func TestDefaultProcessProbe(t *testing.T) {
	probe := DefaultProcessProbe()

	_, rssBytes, _, threads, err := probe()

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if rssBytes <= 0 {
		t.Fatalf("应有 RSS：%d", rssBytes)
	}
	if threads <= 0 {
		t.Fatalf("应有线程/协程数：%d", threads)
	}
}

var errTest = testError{}

type testError struct{}

func (testError) Error() string { return "probe failed" }

// ---------- 活跃请求与资源 ----------

// **读取失败返回 0**。
func TestGetActiveRequests(t *testing.T) {
	// 正常
	got := GetActiveRequests(func(name string) (float64, bool) {
		if name == "instance_active_requests" {
			return 7, true
		}
		return 0, false
	})
	if got != 7 {
		t.Fatalf("应是 7：%d", got)
	}

	// **读不到返回 0**
	if got := GetActiveRequests(func(string) (float64, bool) { return 0, false }); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
	// nil 安全
	if got := GetActiveRequests(nil); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
}

// **RSS 要转成兆字节**。
func TestGetProcessResources(t *testing.T) {
	probe := func() (float64, int64, int64, int, error) {
		// 64 MiB
		return 25.0, 64 * 1024 * 1024, 0, 0, nil
	}

	cpu, rssMB := GetProcessResources(probe)

	if cpu != 25.0 {
		t.Fatalf("CPU 不对：%v", cpu)
	}
	if rssMB != 64.0 {
		t.Fatalf("RSS 应转成兆字节：%v", rssMB)
	}
}

// **失败返回 (0, 0)**。
func TestGetProcessResourcesError(t *testing.T) {
	cpu, rssMB := GetProcessResources(func() (float64, int64, int64, int, error) {
		return 99, 999, 999, 9, errTest
	})

	if cpu != 0 || rssMB != 0 {
		t.Fatalf("应是 (0,0)：%v/%v", cpu, rssMB)
	}

	// nil 安全
	cpu, rssMB = GetProcessResources(nil)
	if cpu != 0 || rssMB != 0 {
		t.Fatalf("应是 (0,0)：%v/%v", cpu, rssMB)
	}
}

// ---------- 注册表 ----------

func TestMetricRegistryGauge(t *testing.T) {
	registry := NewMetricRegistry()

	registry.SetGauge("instance_active_requests", 5)

	value, ok := registry.GaugeValue("instance_active_requests")
	if !ok || value != 5 {
		t.Fatalf("读取不对：%v/%v", value, ok)
	}

	// 覆盖
	registry.SetGauge("instance_active_requests", 3)
	value, _ = registry.GaugeValue("instance_active_requests")
	if value != 3 {
		t.Fatalf("应覆盖：%v", value)
	}
}

// **未登记的名字被拒绝并记录**。
func TestMetricRegistryUnknownName(t *testing.T) {
	registry := NewMetricRegistry()

	// 拼错的名字
	registry.SetGauge("nonexistent_metric", 1)
	if _, ok := registry.GaugeValue("nonexistent_metric"); ok {
		t.Fatal("不该写入")
	}
	// **但应被记录**
	unknown := registry.UnknownNames()
	if len(unknown) != 1 || unknown[0] != "nonexistent_metric" {
		t.Fatalf("应记录未登记名：%v", unknown)
	}

	// 重复记录不重复
	registry.SetGauge("nonexistent_metric", 2)
	if len(registry.UnknownNames()) != 1 {
		t.Fatalf("不该重复：%v", registry.UnknownNames())
	}
}

// **类型不匹配也拒绝**。
func TestMetricRegistryKindMismatch(t *testing.T) {
	registry := NewMetricRegistry()

	// counter 名字当 gauge 写
	registry.SetGauge("http_requests_total", 1)
	if _, ok := registry.GaugeValue("http_requests_total"); ok {
		t.Fatal("类型不匹配不该写入")
	}

	// gauge 名字当 counter 写
	registry.IncCounter("queue_depth", 1)
	if _, ok := registry.CounterValue("queue_depth"); ok {
		t.Fatal("类型不匹配不该写入")
	}
}

func TestMetricRegistryCounter(t *testing.T) {
	registry := NewMetricRegistry()

	registry.IncCounter("http_requests_total", 1)
	registry.IncCounter("http_requests_total", 2)

	value, ok := registry.CounterValue("http_requests_total")
	if !ok || value != 3 {
		t.Fatalf("累计不对：%v", value)
	}
}

// **负增量被忽略**（counter 单调）。
func TestMetricRegistryCounterNegative(t *testing.T) {
	registry := NewMetricRegistry()

	registry.IncCounter("http_requests_total", 5)
	registry.IncCounter("http_requests_total", -3)

	value, _ := registry.CounterValue("http_requests_total")
	if value != 5 {
		t.Fatalf("负增量应忽略：%v", value)
	}
}

func TestMetricRegistryHistogram(t *testing.T) {
	registry := NewMetricRegistry()

	registry.ObserveHistogram("llm_request_duration_seconds", 1.5)
	registry.ObserveHistogram("llm_request_duration_seconds", 2.5)

	samples := registry.HistogramSamples("llm_request_duration_seconds")
	if len(samples) != 2 {
		t.Fatalf("应有 2 个样本：%v", samples)
	}

	// **返回副本**
	samples[0] = 999
	again := registry.HistogramSamples("llm_request_duration_seconds")
	if again[0] != 1.5 {
		t.Fatalf("应是副本：%v", again)
	}

	// 不存在的直方图
	if got := registry.HistogramSamples("nope"); got != nil {
		t.Fatalf("应是 nil：%v", got)
	}
}

func TestMetricRegistryInfo(t *testing.T) {
	registry := NewMetricRegistry()

	registry.SetInfo("engine", map[string]string{"version": "1.0"})

	registry.mu.RLock()
	info := registry.info["engine"]
	registry.mu.RUnlock()

	if info["version"] != "1.0" {
		t.Fatalf("info 不对：%v", info)
	}

	// 类型不匹配
	registry.SetInfo("http_requests_total", map[string]string{"a": "b"})
	if len(registry.UnknownNames()) == 0 {
		t.Fatal("类型不匹配应记录")
	}
}

func TestMetricRegistrySnapshot(t *testing.T) {
	registry := NewMetricRegistry()

	registry.SetGauge("instance_active_requests", 3)
	registry.IncCounter("http_requests_total", 10)

	snapshot := registry.Snapshot()

	if snapshot["instance_active_requests"] != 3 {
		t.Fatalf("快照缺 gauge：%v", snapshot)
	}
	if snapshot["http_requests_total"] != 10 {
		t.Fatalf("快照缺 counter：%v", snapshot)
	}
}

func TestMetricRegistryUptime(t *testing.T) {
	registry := NewMetricRegistry()

	uptime := registry.UptimeSeconds()

	if uptime < 0 {
		t.Fatalf("运行时长不该为负：%v", uptime)
	}
}

// ---------- 描述 ----------

func TestDescribeCatalogue(t *testing.T) {
	desc := DescribeCatalogue()

	if !strings.Contains(desc, "47 total") {
		t.Fatalf("应含总数：%q", desc)
	}
	if !strings.Contains(desc, "29 counter") {
		t.Fatalf("应含 counter 数：%q", desc)
	}
	if !strings.Contains(desc, "4 histogram") {
		t.Fatalf("应含 histogram 数：%q", desc)
	}
	if !strings.Contains(desc, "1 info") {
		t.Fatalf("应含 info 数：%q", desc)
	}
}

// ---------- 端到端 ----------

// 采集 → 写入注册表 → 读取的完整链路。
func TestMetricsEndToEnd(t *testing.T) {
	registry := NewMetricRegistry()

	// 1. 采集进程指标
	probe := func() (float64, int64, int64, int, error) {
		return 5.0, 128 * 1024 * 1024, 256 * 1024 * 1024, 16, nil
	}
	RecordProcessMetrics(probe, registry)

	// 2. 读回验证
	cpu, ok := registry.GaugeValue("process_cpu_percent")
	if !ok || cpu != 5.0 {
		t.Fatalf("CPU 不对：%v", cpu)
	}
	rss, _ := registry.GaugeValue("process_memory_rss_bytes")
	if rss != 128*1024*1024 {
		t.Fatalf("RSS 不对：%v", rss)
	}

	// 3. 资源换算
	resourceCPU, rssMB := GetProcessResources(probe)
	if resourceCPU != 5.0 {
		t.Fatalf("资源 CPU 不对：%v", resourceCPU)
	}
	if rssMB != 128.0 {
		t.Fatalf("资源 RSS 应是 128 MB：%v", rssMB)
	}

	// 4. 活跃请求
	registry.SetGauge("instance_active_requests", 2)
	active := GetActiveRequests(func(name string) (float64, bool) {
		return registry.GaugeValue(name)
	})
	if active != 2 {
		t.Fatalf("活跃请求不对：%d", active)
	}

	// 5. 一个典型的请求生命周期
	registry.IncCounter("http_requests_total", 1)
	registry.ObserveHistogram("http_request_duration_seconds", 0.12)

	snapshot := registry.Snapshot()
	if snapshot["http_requests_total"] != 1 {
		t.Fatalf("请求计数不对：%v", snapshot)
	}
	if len(registry.HistogramSamples("http_request_duration_seconds")) != 1 {
		t.Fatal("应有一个直方图样本")
	}
}

// 目录完整性：所有指标都能按变量名与名字双向查到。
func TestCatalogueRoundTrip(t *testing.T) {
	for _, definition := range MetricCatalogue {
		byName, ok := LookupMetric(definition.Name)
		if !ok {
			t.Errorf("%q 按名字查不到", definition.Name)
			continue
		}
		byVar, ok := LookupMetricByVar(definition.VarName)
		if !ok {
			t.Errorf("%q 按变量名查不到", definition.VarName)
			continue
		}
		if byName.Name != byVar.Name {
			t.Errorf("双向查询不一致：%q vs %q", byName.Name, byVar.Name)
		}
	}
}
