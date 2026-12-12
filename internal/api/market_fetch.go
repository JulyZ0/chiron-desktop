package api

import (
	"context"
	"encoding/base64"

	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/market"
)

type engineDocumentFetcher struct {
	py *engine.UpstreamClient
}

// FetchDocument 抓取市场文档。
//
// **本地实现**（P7-3）：SSRF 校验、手动跟随重定向、双重大小限制都在
// `market_fetch_local.go` 里，不再经由引擎。`py` 字段保留只为兼容既有
// 构造点（`engineDocumentFetcher{py: py}`），不再被使用。
func (f engineDocumentFetcher) FetchDocument(ctx context.Context, url string, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 || maxBytes > market.MaxDocumentBytes {
		maxBytes = market.MaxDocumentBytes
	}

	result := FetchMarketDocument(ctx, url, maxBytes)
	if !result.OK {
		code := result.Error
		if code == "" {
			code = "source_unreachable"
		}
		return nil, market.NewSourceError(code, result.Detail)
	}
	raw, decErr := base64.StdEncoding.DecodeString(result.Body)
	if decErr != nil {
		return nil, market.NewSourceError("source_invalid", "undecodable body")
	}
	return raw, nil
}
