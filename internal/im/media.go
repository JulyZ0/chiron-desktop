package im

import (
	"context"
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxForwardedMediaBytes   = 600 * 1024
	maxForwardedEncodedBytes = 850 * 1024
	inboundMediaLoadTimeout  = 30 * time.Second
)

func (r *Runtime) loadInboundMedia(ctx context.Context, media []InboundMedia) ([]map[string]any, []string) {
	if len(media) == 0 {
		return nil, nil
	}
	attachments := make([]map[string]any, 0, len(media))
	failures := make([]string, 0)
	forwardedBytes := 0
	for _, item := range media {
		name := strings.TrimSpace(item.Name)
		data := item.Data
		mimeType := strings.TrimSpace(item.MIME)

		if data == nil && item.Load != nil {
			loadCtx, cancel := context.WithTimeout(ctx, inboundMediaLoadTimeout)
			loaded, loadedName, err := item.Load(loadCtx)
			cancel()
			if err != nil {
				r.log.Warn("im inbound media load failed", "name", name, "err", err)
				failures = append(failures, mediaFailureText(item))
				continue
			}
			data = loaded
			if name == "" {
				name = strings.TrimSpace(loadedName)
			}
		}
		if len(data) == 0 {
			failures = append(failures, mediaFailureText(item))
			continue
		}
		if len(data) > maxForwardedMediaBytes {
			failures = append(failures, fmt.Sprintf("[附件过大，暂未转发给模型（上限 %d KB）: %s]", maxForwardedMediaBytes/1024, firstNonEmpty(name, "附件")))
			continue
		}
		encodedLen := base64.StdEncoding.EncodedLen(len(data))
		if forwardedBytes+encodedLen > maxForwardedEncodedBytes {
			failures = append(failures, fmt.Sprintf("[本轮附件总量过大，暂未转发给模型: %s]", firstNonEmpty(name, "附件")))
			continue
		}
		forwardedBytes += encodedLen
		if name == "" {
			name = "附件"
		}
		if mimeType == "" || !strings.Contains(mimeType, "/") {
			mimeType = inferMediaMIME(name, data)
		}
		attachments = append(attachments, map[string]any{
			"name":      name,
			"mime_type": mimeType,
			"url":       "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data),
			"is_image":  strings.HasPrefix(strings.ToLower(mimeType), "image/"),
		})
	}
	return attachments, failures
}

func mediaFailureText(item InboundMedia) string {
	if text := strings.TrimSpace(item.FailureText); text != "" {
		return text
	}
	if name := strings.TrimSpace(item.Name); name != "" {
		return fmt.Sprintf("[附件下载失败: %s]", name)
	}
	return "[附件下载失败]"
}

var mediaMIMEByExtension = map[string]string{
	".md":   "text/markdown",
	".csv":  "text/csv",
	".json": "application/json",
	".pdf":  "application/pdf",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".zip":  "application/zip",
}

func inferMediaMIME(name string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(name))
	if v, ok := mediaMIMEByExtension[ext]; ok {
		return v
	}
	if ext != "" {
		if v := mime.TypeByExtension(ext); v != "" {
			return v
		}
	}
	return http.DetectContentType(data)
}
