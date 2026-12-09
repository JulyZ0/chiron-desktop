package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/market"
)

type engineDocumentFetcher struct {
	py *engine.PythonClient
}

type fetchResponse struct {
	OK          bool   `json:"ok"`
	Body        string `json:"body"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"content_type"`
	Bytes       int    `json:"bytes"`
	Error       string `json:"error"`
	Detail      string `json:"detail"`
	MaxBytes    int    `json:"max_bytes"`
}

func (f engineDocumentFetcher) FetchDocument(ctx context.Context, url string, maxBytes int) ([]byte, error) {
	if f.py == nil {
		return nil, market.NewSourceError("source_unreachable", "engine client unavailable")
	}
	if maxBytes <= 0 || maxBytes > market.MaxDocumentBytes {
		maxBytes = market.MaxDocumentBytes
	}

	var resp fetchResponse
	err := f.py.PostJSON(ctx, "/v1/internal/market/fetch", map[string]any{
		"url":       url,
		"max_bytes": maxBytes,
	}, &resp)
	if err != nil {
		return nil, classifyEngineFetchError(err)
	}
	if !resp.OK {
		if resp.Error == "" {
			return nil, market.NewSourceError("source_unreachable", resp.Detail)
		}
		return nil, market.NewSourceError(resp.Error, resp.Detail)
	}

	raw, decErr := base64.StdEncoding.DecodeString(resp.Body)
	if decErr != nil {
		return nil, market.NewSourceError("source_invalid", "engine returned undecodable body")
	}
	return raw, nil
}

func classifyEngineFetchError(err error) error {
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.DeadlineExceeded),
		strings.Contains(msg, "deadline exceeded"),
		strings.Contains(msg, "timeout"):
		return market.NewSourceError("source_timeout", err.Error())
	case strings.Contains(msg, "400"), strings.Contains(msg, "422"):
		return market.NewSourceError("source_invalid", err.Error())
	}
	return market.NewSourceError("source_unreachable", fmt.Sprintf("engine fetch failed: %.200s", err.Error()))
}
