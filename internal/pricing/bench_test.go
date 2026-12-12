package pricing

import (
	"fmt"
	"testing"
)

var (
	benchPrices map[string]ModelPrice
	benchModel  string
	benchReason string
)

func benchPortkeyPayload() map[string]any {
	models := make(map[string]any, 50)
	for i := 0; i < 50; i++ {
		models[fmt.Sprintf("model-%d", i)] = map[string]any{
			"pricing_config": map[string]any{
				"pay_as_you_go": map[string]any{
					"request_token":  map[string]any{"price": 0.00003},
					"response_token": map[string]any{"price": 0.00006},
				},
			},
		}
	}
	return models
}

func BenchmarkParsePortkey(b *testing.B) {
	payload := benchPortkeyPayload()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchPrices = ParsePortkey(payload, "openai")
	}
}

func BenchmarkNormalizeModel(b *testing.B) {
	const name = "OpenAI/GPT-4o_2024-08-06"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		benchModel = NormalizeModel(name)
	}
}

func BenchmarkSanitizeReason(b *testing.B) {
	const raw = "request failed: https://api.example.com/v1/chat?key=abc " +
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		benchReason = SanitizeReason(raw, 200)
	}
}
