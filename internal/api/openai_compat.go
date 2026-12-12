package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/id"
)

const (
	openAICompletionsPath = "/v1/chat/completions"

	openAIMaxBodyBytes = 16 << 20

	openAIMaxResponseBytes = 32 << 20

	openAIStreamWriteTimeout = 30 * time.Second
)

type openAIChatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type openAIChatRequest struct {
	Model               string              `json:"model"`
	Messages            []openAIChatMessage `json:"messages"`
	Stream              bool                `json:"stream"`
	Tools               []json.RawMessage   `json:"tools"`
	ToolChoice          json.RawMessage     `json:"tool_choice"`
	N                   *int                `json:"n"`
	MaxTokens           *int                `json:"max_tokens"`
	MaxCompletionTokens *int                `json:"max_completion_tokens"`
}

type openAIUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	PromptTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type openAIResponseProbe struct {
	Model   string            `json:"model"`
	Usage   *openAIUsage      `json:"usage"`
	Error   *openAIError      `json:"error"`
	Choices []json.RawMessage `json:"choices"`
}

type openAIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

func writeOpenAIError(w http.ResponseWriter, status int, message, errType, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": openAIError{Message: message, Type: errType, Code: code},
	})
}

func OpenAICompletionsHandler(upstreamClient *engine.UpstreamClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.UserID == "" || claims.TenantID == 0 {
			writeOpenAIError(w, http.StatusUnauthorized,
				"missing tenant context", "invalid_request_error", "unauthenticated")
			return
		}
		if scope, used, limit := costBreakerExceeded(r.Context(), claims.TenantID, claims.UserID); scope != "" {
			writeOpenAIError(w, http.StatusTooManyRequests,
				fmt.Sprintf("daily cost budget exceeded for this %s (today: %d / %d cents)", scope, used, limit),
				"rate_limit_error", "daily_cost_limit_exceeded")
			return
		}
		if upstreamClient == nil {
			writeOpenAIError(w, http.StatusServiceUnavailable,
				"inference engine is not available", "server_error", "engine_unavailable")
			return
		}
		if r.ContentLength > openAIMaxBodyBytes {
			writeOpenAIError(w, http.StatusRequestEntityTooLarge,
				"request body too large", "invalid_request_error", "body_too_large")
			return
		}

		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, openAIMaxBodyBytes))
		if err != nil {
			writeOpenAIError(w, http.StatusBadRequest,
				"failed to read request body", "invalid_request_error", "invalid_body")
			return
		}

		var req openAIChatRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			writeOpenAIError(w, http.StatusBadRequest,
				"request body is not valid JSON: "+err.Error(), "invalid_request_error", "invalid_body")
			return
		}
		if denied, msg, code := validateOpenAIRequest(&req); denied {
			writeOpenAIError(w, http.StatusBadRequest, msg, "invalid_request_error", code)
			return
		}

		target := openAICompletionsPath +
			"?user_id=" + url.QueryEscape(claims.UserID) +
			"&tenant_id=" + tenantStr(claims.TenantID)

		slog.Info("openai completions",
			"tenant_id", claims.TenantID,
			"user_id", claims.UserID,
			"model", req.Model,
			"messages", len(req.Messages),
			"stream", req.Stream,
		)

		if req.Stream {
			proxyOpenAIStream(w, r, upstreamClient, target, raw, claims)
			return
		}
		proxyOpenAIOnce(w, r, upstreamClient, target, raw, claims)
	}
}

func validateOpenAIRequest(req *openAIChatRequest) (denied bool, msg, code string) {
	if req.Model == "" {
		return true, "model is required", "model_required"
	}
	if len(req.Messages) == 0 {
		return true, "messages must not be empty", "messages_required"
	}
	if len(req.Tools) > 0 || len(bytes.TrimSpace(req.ToolChoice)) > 0 {
		return true, "tools/tool_choice are not supported by this endpoint yet; " +
			"send a plain chat request", "tools_not_supported"
	}
	if req.N != nil && *req.N > 1 {
		return true, "n > 1 is not supported; send one choice per request", "n_not_supported"
	}
	return false, "", ""
}

func proxyOpenAIOnce(
	w http.ResponseWriter,
	r *http.Request,
	upstreamClient *engine.UpstreamClient,
	target string,
	body []byte,
	claims *auth.Claims,
) {
	resp, err := upstreamClient.PostResponse(r.Context(), target, body)
	if err != nil {
		slog.Error("openai completions: engine call failed", "error", err)
		writeOpenAIError(w, http.StatusBadGateway,
			"upstream inference failed", "upstream_error", "upstream_failed")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	payload, readErr := io.ReadAll(io.LimitReader(resp.Body, openAIMaxResponseBytes))
	if readErr != nil {
		slog.Error("openai completions: read engine response failed", "error", readErr)
		writeOpenAIError(w, http.StatusBadGateway,
			"upstream inference failed", "upstream_error", "upstream_failed")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	if _, err := w.Write(payload); err != nil {
		slog.Debug("openai completions: write response failed", "error", err)
	}

	if resp.StatusCode == http.StatusOK {
		var probe openAIResponseProbe
		if err := json.Unmarshal(payload, &probe); err == nil {
			recordOpenAIUsage(r, claims, probe.Model, probe.Usage)
		} else {
			slog.Warn("openai completions: unparsable response, usage not recorded",
				"error", err)
		}
	}
}

func proxyOpenAIStream(
	w http.ResponseWriter,
	r *http.Request,
	upstreamClient *engine.UpstreamClient,
	target string,
	body []byte,
	claims *auth.Claims,
) {
	resp, err := upstreamClient.PostStreamResponse(r.Context(), target, body)
	if err != nil {
		slog.Error("openai completions: engine stream call failed", "error", err)
		writeOpenAIError(w, http.StatusBadGateway,
			"upstream inference failed", "upstream_error", "upstream_failed")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, openAIMaxResponseBytes))
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(payload)
		return
	}

	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		slog.Warn("openai stream: cannot exempt write timeout (long streams will be cut)", "error", err)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	reader := bufio.NewReaderSize(resp.Body, 64*1024)
	var probe openAIStreamProbe

	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			probeStreamFrame(line, &probe)

			_ = rc.SetWriteDeadline(time.Now().Add(openAIStreamWriteTimeout))
			if _, werr := w.Write(line); werr != nil {
				slog.Debug("openai completions: stream write failed, closing", "error", werr)
				break
			}
			if len(bytes.TrimSpace(line)) == 0 {
				if ferr := rc.Flush(); ferr != nil {
					slog.Debug("openai completions: stream flush failed, closing", "error", ferr)
					break
				}
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				slog.Warn("openai completions: stream read stopped", "error", readErr)
			}
			break
		}
	}

	recordOpenAIUsage(r, claims, probe.model(), probe.usage())
}

type openAIStreamProbe struct {
	modelName string
	usageData *openAIUsage
}

func (p *openAIStreamProbe) model() string {
	if p == nil {
		return ""
	}
	return p.modelName
}

func (p *openAIStreamProbe) usage() *openAIUsage {
	if p == nil {
		return nil
	}
	return p.usageData
}

func probeStreamFrame(line []byte, probe *openAIStreamProbe) {
	trimmed := bytes.TrimSpace(line)
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		return
	}
	payload := bytes.TrimSpace(trimmed[len("data:"):])
	if len(payload) == 0 || payload[0] != '{' {
		return
	}
	var frame struct {
		Model string       `json:"model"`
		Usage *openAIUsage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &frame); err != nil {
		return
	}
	if frame.Model != "" {
		probe.modelName = frame.Model
	}
	if frame.Usage != nil {
		probe.usageData = frame.Usage
	}
}

func recordOpenAIUsage(
	r *http.Request,
	claims *auth.Claims,
	model string,
	usage *openAIUsage,
) {
	input, output, cached := 0, 0, 0
	if usage != nil {
		input = usage.PromptTokens
		output = usage.CompletionTokens
		cached = usage.PromptTokensDetails.CachedTokens
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sessionID := r.Header.Get("X-Session-Id")
	RecordUsageEvent(ctx, UsageEvent{
		TenantID:     claims.TenantID,
		UserID:       claims.UserID,
		SessionID:    sessionID,
		TurnID:       id.NextID(),
		Model:        model,
		InputTokens:  input,
		OutputTokens: output,
		CachedTokens: cached,
		CostCents:    usageCostCents(ctx, model, input, output, cached),
	})
}

func registerOpenAICompatRoutes(
	mux *http.ServeMux,
	authMW, rlMW routeMiddleware,
	upstreamClient *engine.UpstreamClient,
) {
	mux.Handle("POST /v1/chat/completions", authMW(rlMW(OpenAICompletionsHandler(upstreamClient))))
}
