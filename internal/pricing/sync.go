package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	configpricing "github.com/JulyZ0/chiron-desktop/internal/config/pricing"
)

// Source 描述一个价格源。对应 sync.py:23 的 SOURCES。
type Source struct {
	Parser   string
	URL      string
	Provider string
}

// Sources 与 sync.py:23 的 SOURCES 逐条对应；顺序决定交叉验证时优先采信谁。
// Sources 来自**唯一数据源** internal/config/pricing/pricing.toml。
//
// 顺序即优先级：交叉验证时靠前的源优先采信，加载结果保持文件里的出现顺序。
var Sources = mustLoadSources()

// mustLoadSources 把数据文件映射成本包的类型。
func mustLoadSources() []Source {
	sources, err := configpricing.Load()
	if err != nil {
		panic("pricing: 加载价格源失败（internal/config/pricing/pricing.toml）：" + err.Error())
	}
	out := make([]Source, 0, len(sources))
	for _, source := range sources {
		out = append(out, Source{Parser: source.Parser, URL: source.URL, Provider: source.Provider})
	}
	return out
}

// FetchMaxBytes 是单个价格源响应体上限（这三家的数据集都在 1MB 量级）。
const FetchMaxBytes = 8 << 20

// SourceStatus 对应 price_source_status 表的一行。对应 sync.py:58。
type SourceStatus struct {
	SourceKey  string `json:"source_key"`
	Parser     string `json:"parser"`
	Provider   string `json:"provider"`
	URLHost    string `json:"url_host"`
	Status     string `json:"status"`
	Rows       int    `json:"rows"`
	DurationMS int    `json:"duration_ms"`
	Error      string `json:"error"`
}

// BuildSourceStatus 组装一条源健康记录。对应 sync.py:73。
func BuildSourceStatus(parser, provider, rawURL string, rows, durationMS int, errText string) SourceStatus {
	status := "empty"
	if errText != "" {
		status = "failed"
	} else if rows > 0 {
		status = "ok"
	}
	host := ""
	if parsed, err := url.Parse(rawURL); err == nil {
		host = parsed.Hostname()
	}
	key := parser
	if provider != "" {
		key = parser + ":" + provider
	}
	if errText != "" {
		errText = SanitizeReason(errText, ErrorMaxChars)
	}
	if rows < 0 {
		rows = 0
	}
	if durationMS < 0 {
		durationMS = 0
	}
	return SourceStatus{
		SourceKey: key, Parser: parser, Provider: provider, URLHost: host,
		Status: status, Rows: rows, DurationMS: durationMS, Error: errText,
	}
}

// SourcePrices 保留源名，CrossValidate 依赖调用方给出的顺序。
type SourcePrices struct {
	Source string
	Prices map[string]ModelPrice
}

// CrossValidate 取多源一致的价格。对应 sync.py:213。
//
// 只有至少两个源给出、且两两落在 tolerance 内的模型才会被采信；
// 单源与分歧都丢弃（分歧会作为诊断信息返回）。
func CrossValidate(ordered []SourcePrices, tolerance float64) ([]ModelPrice, []string) {
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}
	type candidate struct {
		source string
		price  ModelPrice
	}
	byModel := map[string][]candidate{}
	for _, sourcePrices := range ordered {
		for norm, price := range sourcePrices.Prices {
			byModel[norm] = append(byModel[norm], candidate{source: sourcePrices.Source, price: price})
		}
	}

	keys := make([]string, 0, len(byModel))
	for key := range byModel {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	agreed := make([]ModelPrice, 0, len(keys))
	disagreements := make([]string, 0)
	for _, key := range keys {
		entries := byModel[key]
		if len(entries) < 2 {
			continue
		}
		first := entries[0].price
		consistent := true
		for _, other := range entries[1:] {
			if !closeEnough(first, other.price, tolerance) {
				consistent = false
				break
			}
		}
		if consistent {
			agreed = append(agreed, first)
			continue
		}
		parts := make([]string, 0, len(entries))
		for _, entry := range entries {
			parts = append(parts, fmt.Sprintf("%s=%.4f/%.4f", entry.source, entry.price.InputPer1K, entry.price.OutputPer1K))
		}
		disagreements = append(disagreements, key+": "+strings.Join(parts, ", "))
	}
	return agreed, disagreements
}

func closeEnough(a, b ModelPrice, tolerance float64) bool {
	for _, pair := range [][2]float64{{a.InputPer1K, b.InputPer1K}, {a.OutputPer1K, b.OutputPer1K}} {
		scale := math.Max(math.Abs(pair[0]), math.Abs(pair[1]))
		if scale < 1e-9 {
			scale = 1e-9
		}
		if math.Abs(pair[0]-pair[1])/scale > tolerance {
			return false
		}
	}
	return true
}

// Fetcher 抓取一个价格源，返回原始 JSON。
type Fetcher func(ctx context.Context, rawURL string, maxBytes int) ([]byte, error)

// Writer 把交叉验证后的价格写入存储，返回写入条数。
type Writer func(ctx context.Context, prices []ModelPrice, sources []string) (int, error)

// StatusWriter 写价格源健康记录。
type StatusWriter func(ctx context.Context, statuses []SourceStatus) error

// SyncOnce 跑一轮同步：抓取 → 解析 → 交叉验证 → 写库。
//
// 源级失败只记健康状态、不中断；写库失败会返回，而健康记录已经落库。
func SyncOnce(ctx context.Context, fetch Fetcher, write Writer, writeStatus StatusWriter) (int, []string, error) {
	if fetch == nil || write == nil {
		return 0, nil, fmt.Errorf("pricing: fetch and write are required")
	}
	ordered := make([]SourcePrices, 0, len(Sources))
	base := map[string]bool{}
	statuses := make([]SourceStatus, 0, len(Sources))
	for _, source := range Sources {
		started := time.Now()
		prices, err := fetchAndParse(ctx, source, fetch)
		duration := time.Since(started).Milliseconds()
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		statuses = append(statuses, BuildSourceStatus(
			source.Parser, source.Provider, source.URL, len(prices), int(duration), errText,
		))
		if err != nil || len(prices) == 0 {
			continue
		}
		key := source.Parser
		if source.Provider != "" {
			key = source.Parser + ":" + source.Provider
		}
		ordered = append(ordered, SourcePrices{Source: key, Prices: prices})
		base[source.Parser] = true
	}

	if writeStatus != nil {
		// 诊断表写失败不影响同步结果（对应 sync.py:349 的 debug 日志）。
		_ = writeStatus(ctx, statuses)
	}
	if len(ordered) == 0 {
		return 0, nil, nil
	}

	agreed, disagreements := CrossValidate(ordered, DefaultTolerance)
	sources := make([]string, 0, len(base))
	for name := range base {
		sources = append(sources, name)
	}
	sort.Strings(sources)
	written, err := write(ctx, agreed, sources)
	return written, disagreements, err
}

func fetchAndParse(ctx context.Context, source Source, fetch Fetcher) (map[string]ModelPrice, error) {
	body, err := fetch(ctx, source.URL, FetchMaxBytes)
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	switch source.Parser {
	case "llmrates":
		return ParseLLMRates(payload, source.Provider).Prices, nil
	case "portkey":
		return ParsePortkey(payload, source.Provider), nil
	case "pricetoken":
		return ParsePriceToken(payload, source.Provider), nil
	default:
		return nil, fmt.Errorf("no parser for source %s", source.Parser)
	}
}

// SyncEnabled 判断是否启用同步。对应 sync.py:424。
func SyncEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MODEL_PRICE_SYNC"))) {
	case "0", "off", "false", "no":
		return false
	}
	return true
}

// IntervalSeconds 读同步间隔；非法或过小都回落默认值。对应 sync.py:430。
func IntervalSeconds() int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MODEL_PRICE_SYNC_INTERVAL_SECONDS")))
	if err != nil || value < 60 {
		return DefaultIntervalSeconds
	}
	return value
}
