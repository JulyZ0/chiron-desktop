package pricing

// 三个价格源的解析器。对应 sync.py:132-206。
//
// 三家给的单位不同，统一到「每 1k token 的美元价」：
//   - portkey：per-token 价格 → ×10
//   - llmrates / pricetoken：per-million 价格 → ÷1000

// ParsePortkey 解析 portkey 的定价 payload。
//
// 对应 sync.py:132。结构：`{model: {pricing_config: {pay_as_you_go: {request_token: {price}, response_token: {price}}}}}`。
// 两向价格都非正时跳过该条——那是「未定价」而不是「免费」。
func ParsePortkey(payload map[string]any, provider string) map[string]ModelPrice {
	if provider == "" {
		provider = "openai"
	}
	out := map[string]ModelPrice{}

	for model, rawEntry := range payload {
		entry := asMap(rawEntry)
		if entry == nil {
			continue
		}
		pricingConfig := asMap(entry["pricing_config"])
		if pricingConfig == nil {
			continue
		}
		payg := asMap(pricingConfig["pay_as_you_go"])
		if payg == nil {
			continue
		}

		req := toFloat(asMap(payg["request_token"])["price"])
		resp := toFloat(asMap(payg["response_token"])["price"])
		if req <= 0 && resp <= 0 {
			continue
		}

		out[NormalizeModel(model)] = ModelPrice{
			Model:       model,
			Provider:    provider,
			InputPer1K:  req * 10,
			OutputPer1K: resp * 10,
		}
	}
	return out
}

// LLMRatesResult 是 llmrates 的解析结果与统计。
type LLMRatesResult struct {
	Prices map[string]ModelPrice
	// SkippedCurrency 是被跳过的非 USD 条目数，供指标统计。
	SkippedCurrency int
}

// ParseLLMRates 解析 llmrates 的定价 payload。
//
// 对应 sync.py:150。只接受 USD：混入其他币种会让交叉验证得出错误结论
// （同一模型两个「价格」相差 100 倍其实只是币种不同）。
//
// 同一模型有多档价格时取**第一个有效**的（源实现在成功写入后 break）。
func ParseLLMRates(payload map[string]any, provider string) LLMRatesResult {
	out := map[string]ModelPrice{}
	skipped := 0

	for _, rawEntry := range asSlice(payload["models"]) {
		entry := asMap(rawEntry)
		if entry == nil {
			continue
		}
		name := asString(entry["name"])
		if name == "" {
			continue
		}

		entryProvider := asString(asMap(entry["provider"])["slug"])
		if entryProvider == "" {
			entryProvider = provider
		}

		for _, rawPrice := range asSlice(entry["prices"]) {
			price := asMap(rawPrice)
			if price == nil {
				continue
			}
			unit := asString(price["priceUnit"])
			if unit == "" {
				unit = "USD"
			}
			if !equalFoldASCII(unit, "USD") {
				skipped++
				continue
			}

			inp := toFloat(price["inputPricePerMillion"])
			outp := toFloat(price["outputPricePerMillion"])
			if inp <= 0 && outp <= 0 {
				continue
			}
			out[NormalizeModel(name)] = ModelPrice{
				Model:       name,
				Provider:    entryProvider,
				InputPer1K:  inp / 1000,
				OutputPer1K: outp / 1000,
			}
			break // 同一模型只取第一个有效价格
		}
	}

	return LLMRatesResult{Prices: out, SkippedCurrency: skipped}
}

// ParsePriceToken 解析 pricetoken 的定价 payload。
//
// 对应 sync.py:184。只收 status=active 的条目——下架模型的旧价格留着会污染
// 交叉验证（它不再是任何可信源的交集）。
func ParsePriceToken(payload map[string]any, provider string) map[string]ModelPrice {
	out := map[string]ModelPrice{}

	for _, rawEntry := range asSlice(payload["data"]) {
		entry := asMap(rawEntry)
		if entry == nil {
			continue
		}
		status := asString(entry["status"])
		if status == "" {
			status = "active"
		}
		if !equalFoldASCII(status, "active") {
			continue
		}

		name := asString(entry["modelId"])
		if name == "" {
			name = asString(entry["displayName"])
		}
		if name == "" {
			continue
		}

		inp := toFloat(entry["inputPerMTok"])
		outp := toFloat(entry["outputPerMTok"])
		if inp <= 0 && outp <= 0 {
			continue
		}

		entryProvider := asString(entry["provider"])
		if entryProvider == "" {
			entryProvider = provider
		}
		out[NormalizeModel(name)] = ModelPrice{
			Model:       name,
			Provider:    entryProvider,
			InputPer1K:  inp / 1000,
			OutputPer1K: outp / 1000,
		}
	}
	return out
}

// Parsers 按源名字索引解析器。对应 sync.py:208 的 PARSERS。
var Parsers = map[string]func(map[string]any, string) map[string]ModelPrice{
	"portkey":    ParsePortkey,
	"pricetoken": ParsePriceToken,
}

func asString(raw any) string {
	if s, ok := raw.(string); ok {
		return s
	}
	return ""
}

// equalFoldASCII 做大小写不敏感比较（只处理 ASCII，足够覆盖 currency/status 这类字段）。
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
