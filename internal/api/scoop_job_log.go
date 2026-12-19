package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/scoop"
)

// JobLog 以 SSE 流式输出安装任务日志。
//
// 帧协议（与 /events 同风格）：
//
//	event: log   data: {"seq":N,"stream":"stdout|stderr|event","text":"...","at":"..."}
//	event: done  data: {任务终态快照}
//
// 支持断线续传：`?after=<seq>` 从该序号之后继续。任务结束后连接立即
// 重放全部日志并发送 done，不会挂着等超时。
func (h *ScoopHandler) JobLog(w http.ResponseWriter, r *http.Request) {
	value, ok := h.jobs.Load(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "scoop.job_not_found",
			"message": "任务不存在或已过期",
		})
		return
	}
	job, ok := value.(*scoopJob)
	if !ok || job.Log == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "scoop.internal"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		InternalError(w, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		slog.Warn("scoop job log: cannot exempt write timeout", "error", err)
	}
	// 每帧重设写超时：长任务中间可能几十秒没有输出，不能因此断开。
	writeFrame := func(frame string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		if _, err := io.WriteString(w, frame); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	var after int64
	if raw := r.URL.Query().Get("after"); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			after = parsed
		}
	}

	reportedDropped := int64(-1)
	for {
		page := job.Log.Wait(r.Context(), after)
		// 早期行被环形缓冲淘汰时明确告知，不能让调用方以为日志完整。
		if page.Dropped > 0 && page.Dropped != reportedDropped {
			reportedDropped = page.Dropped
			notice, _ := json.Marshal(scoop.LogLine{
				Stream: scoop.LogEvent,
				Text:   fmt.Sprintf("更早的 %d 行日志已超出缓冲上限被淘汰", page.Dropped),
				At:     time.Now(),
			})
			if !writeFrame(fmt.Sprintf("event: log\ndata: %s\n\n", notice)) {
				return
			}
		}
		for _, line := range page.Lines {
			payload, err := json.Marshal(line)
			if err != nil {
				continue
			}
			if !writeFrame(fmt.Sprintf("event: log\ndata: %s\n\n", payload)) {
				return
			}
			after = line.Seq
		}
		if page.Closed {
			payload, err := json.Marshal(job.snapshot())
			if err != nil {
				return
			}
			writeFrame(fmt.Sprintf("event: done\ndata: %s\n\n", payload))
			return
		}
		if r.Context().Err() != nil {
			return
		}
	}
}
