package gateway

import (
	"context"
	"log/slog"
	"time"
)

// StreamBufferSize 是流式输出的缓冲深度。
//
// 16：够吸收下游短暂的消费抖动，又不会让内存随慢消费者无限增长。
// 缓冲满时会阻塞上游读取——这是**刻意**的：慢消费者应该产生背压，
// 而不是让中间层无限缓冲。
const StreamBufferSize = 16

// ChatStream 执行一次流式对话补全。
//
// 对应 router.py:458 的 chat_stream。返回的 channel 由内部 goroutine 驱动，
// 关闭即表示结束。所有错误也通过 channel 里的 ChatResponse 传递
// （finish_reason="error"），与 Chat 保持一致。
//
// 与 Chat 的四处差异：
//  1. 逐块下发，调用方不必等全量
//  2. 累积内容/tool_calls/finish_reason/token 用量，供缓存与预算使用
//  3. 缓存存储在流**结束后**，且要求累积内容非空——流中途失败时缓存空回答
//     会让下次请求拿到一个空响应
//  4. 预算结算有三种情形（见 defer 里的注释），其中「消费者中途断开」
//     必须释放预扣而不是结算
func (o *Orchestrator) ChatStream(ctx context.Context, req ChatRequest) <-chan ChatResponse {
	out := make(chan ChatResponse, StreamBufferSize)

	go func() {
		defer close(out)
		o.runStream(ctx, req, out)
	}()

	return out
}

func (o *Orchestrator) runStream(ctx context.Context, req ChatRequest, out chan<- ChatResponse) {
	emit := func(response ChatResponse) bool {
		select {
		case out <- response:
			return true
		case <-ctx.Done():
			return false
		}
	}

	messages, err := NormalizeMessages(req.Messages)
	if err != nil {
		emit(errorResponse(req.Model, "none", err.Error()))
		return
	}

	var provider LLMProvider
	var cacheTenant int64
	var cacheUser string
	var cachePrivate bool
	cacheReady := false

	if o.Cache != nil && len(req.Tools) == 0 && o.CacheIdentity != nil {
		cacheTenant, cacheUser, cachePrivate = o.CacheIdentity(req.TenantID, req.Private)
		if !cachePrivate && cacheTenant != 0 && cacheUser != "" && req.Model != "" {
			tenant := req.TenantID
			if tenant == 0 {
				tenant = cacheTenant
			}
			provider = o.Selector.Select(req.Model, req.ProviderHint, tenant, false, o.Refresh)
			if provider == nil {
				emit(errorResponse(req.Model, "none", o.noProviderMessage(req.Model)))
				return
			}
			cacheReady = true

			opts := CacheOptions{
				UserID:         cacheUser,
				Private:        cachePrivate,
				PolicyDigest:   policyDigestFor(req),
				ModelLineage:   provider.Name() + ":" + req.Model,
				ResponseFormat: req.ResponseFormat,
			}
			if cached := o.Cache.Lookup(tenantString(cacheTenant, req.TenantID), req.Model,
				messages, req.Tools, req.Temperature, opts); cached != nil {
				cached.Provider = provider.Name()
				cached.Model = req.Model
				emit(*cached)
				return
			}
		}
	}

	if o.ModelRateReason != nil {
		if scope := o.ModelRateReason(req.TenantID); scope != "" {
			response := errorResponse(req.Model, "none", "model calls rate limited for this "+scope)
			response.ErrorCode = "rate_limited"
			emit(response)
			return
		}
	}

	if provider == nil {
		provider = o.Selector.Select(req.Model, req.ProviderHint, req.TenantID, false, o.Refresh)
	}
	if provider == nil {
		emit(errorResponse(req.Model, "none", o.noProviderMessage(req.Model)))
		return
	}

	estimate := req.MaxTokens
	if estimate <= 0 {
		estimate = PreflightTokens
	}
	var reservation *Reservation
	if o.Budget != nil && req.TenantID != 0 {
		reserved, reserveErr := ReserveBudget(ctx, o.Budget, req.TenantID, estimate, 0)
		if reserveErr != nil {
			slog.Warn("流式：预算预扣失败，继续执行", "tenant", req.TenantID, "err", reserveErr)
		} else if reserved == nil {
			emit(errorResponse(req.Model, provider.Name(),
				"token budget exceeded for tenant "+itoa(req.TenantID)))
			return
		} else {
			reservation = reserved
		}
	}

	start := time.Now()
	span := o.span(providerSpanInfo{model: req.Model, provider: provider.Name(), tenantID: req.TenantID, stream: true})

	var (
		fullContent   string
		fullToolCalls []ToolCall
		finishReason  string
		totalInput    int
		totalOutput   int
		failed        bool
	)

	// defer 里的收尾：预算结算、延迟平滑、用量上报。
	//
	// 预算的三种情形对应源实现的 finally：
	//  1. 消费者中途断开（ctx 取消）→ **释放**：请求没完成，不该计费
	//  2. finish_reason=error 或有异常 → **释放**：同上
	//  3. 正常结束 → **结算**：按累积的实际用量
	//
	// 第 1 条最容易漏。不释放的话，每次用户点「停止生成」都会占着一笔额度，
	// 攒够几个小时就让这个租户看起来「预算永久不足」。
	defer func() {
		if reservation != nil && o.Budget != nil {
			var settleErr error
			switch {
			case ctx.Err() != nil:
				settleErr = ReleaseBudget(context.WithoutCancel(ctx), o.Budget, reservation)
			case failed || finishReason == "error":
				settleErr = ReleaseBudget(context.WithoutCancel(ctx), o.Budget, reservation)
			default:
				settleErr = CommitBudget(context.WithoutCancel(ctx), o.Budget, reservation,
					totalInput+totalOutput)
			}
			if settleErr != nil {
				// 结算失败不阻断：流已经发完了，账务问题不该变成调用方看到的错误。
				slog.Warn("流式：预算结算失败", "tenant", req.TenantID, "err", settleErr)
			}
		}

		elapsed := time.Since(start)
		if o.Selector != nil {
			name := provider.Name()
			previous := o.Selector.Latencies[name]
			if previous == 0 {
				previous = 500
			}
			o.Selector.Latencies[name] = previous*(1-LatencySmoothing) +
				float64(elapsed.Milliseconds())*LatencySmoothing
		}
		if o.OnUsage != nil {
			o.OnUsage(provider.Name(), req.Model, req.TenantID, ChatResponse{
				Content:      fullContent,
				FinishReason: finishReason,
				InputTokens:  totalInput,
				OutputTokens: totalOutput,
			}, elapsed)
		}
		if o.OnSpanEnd != nil {
			o.OnSpanEnd(span)
		}
	}()

	opts := ChatOptions{
		MaxTokens:      req.MaxTokens,
		Temperature:    req.Temperature,
		Tools:          req.Tools,
		ResponseFormat: req.ResponseFormat,
	}

	chunks, streamErr := provider.ChatStream(ctx, messages, req.Model, opts)
	if streamErr != nil {
		failed = true
		if !IsDeterministicClientError(streamErr) {
			o.breakerFor(provider.Name()).RecordFailure()
		}
		if o.Keys != nil {
			o.Keys.NoteLastError(provider.Name(), streamErr)
		}
		if o.OnError != nil {
			o.OnError(provider.Name(), req.Model, streamErr)
		}
		emit(errorResponse(req.Model, provider.Name(), streamErr.Error()))
		return
	}

	for chunk := range chunks {
		chunk.Provider = provider.Name()
		chunk.Model = req.Model

		if chunk.Content != "" {
			fullContent += chunk.Content
		}
		if len(chunk.ToolCalls) > 0 {
			fullToolCalls = append(fullToolCalls, chunk.ToolCalls...)
		}
		if chunk.FinishReason != "" {
			finishReason = chunk.FinishReason
		}
		if chunk.InputTokens > 0 {
			totalInput += chunk.InputTokens
		}
		if chunk.OutputTokens > 0 {
			totalOutput += chunk.OutputTokens
		}

		if !emit(chunk) {
			// 消费者提前断开：直接返回，defer 会释放预扣。
			return
		}
	}

	o.breakerFor(provider.Name()).RecordSuccess()

	// 存缓存：要求累积内容非空，否则下次请求会拿到一个空回答。
	if o.Cache != nil && cacheReady && len(req.Tools) == 0 &&
		finishReason != "error" && fullContent != "" {
		cacheOpts := CacheOptions{
			UserID:         cacheUser,
			Private:        cachePrivate,
			PolicyDigest:   policyDigestFor(req),
			ModelLineage:   provider.Name() + ":" + req.Model,
			ResponseFormat: req.ResponseFormat,
		}
		o.Cache.Store(tenantString(cacheTenant, req.TenantID), req.Model,
			messages, req.Tools, req.Temperature,
			ChatResponse{
				Content:      fullContent,
				ToolCalls:    fullToolCalls,
				FinishReason: finishReason,
				InputTokens:  totalInput,
				OutputTokens: totalOutput,
				Provider:     provider.Name(),
				Model:        req.Model,
			}, cacheOpts)
	}
}

// itoa 是简单的整数转字符串（避免为一个调用引入 strconv 依赖的视觉噪音）。
func itoa(value int64) string {
	return tenantString(value, 0)
}
