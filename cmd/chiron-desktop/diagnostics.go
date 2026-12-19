package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 前端诊断通道。
//
// 起因：界面出现"列表与健康面板全空"，而后端经实测完全正常
// （本地引导能签发 token、带 token 请求 /v1/system/components 返回 200 与真实数据）。
// 也就是说故障在前端请求链路里，而 release 构建拿不到 webview 的 console。
//
// 做法：在**页面同源**上开一个只写的诊断端点，前端把自身状态写进来，
// 由这里追加到 startup.log（应用唯一可见的日志）。
// 同源是关键：即使桥接与 apiUrl 都不可用，这个请求也能到达。
const (
	diagPath      = "/__chiron/diag"
	diagBodyLimit = 8 << 10
)

var (
	diagMu      sync.RWMutex
	diagLogPath string
)

// setDiagnosticLogPath 设置诊断写入的日志文件（由 main 在栈就绪后调用）。
func setDiagnosticLogPath(path string) {
	diagMu.Lock()
	diagLogPath = strings.TrimSpace(path)
	diagMu.Unlock()
}

func currentDiagnosticLogPath() string {
	diagMu.RLock()
	defer diagMu.RUnlock()
	return diagLogPath
}

// withFrontendDiagnostics 包一层：拦截诊断上报，其余原样交给资产处理器。
func withFrontendDiagnostics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != diagPath {
			next.ServeHTTP(writer, request)
			return
		}
		if request.Method != http.MethodPost {
			writer.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(request.Body, diagBodyLimit))
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		writeDiagnostic(string(body))
		writer.WriteHeader(http.StatusNoContent)
	})
}

// writeDiagnostic 把一条前端上报写进启动日志（单行化，避免破坏日志结构）。
func writeDiagnostic(raw string) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return
	}
	if compact, err := compactJSON(text); err == nil {
		text = compact
	}
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " ")
	if len(text) > diagBodyLimit {
		text = text[:diagBodyLimit]
	}

	path := currentDiagnosticLogPath()
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	line := fmt.Sprintf("%s [frontend%s %s\n",
		time.Now().Format(time.RFC3339), "", text)
	_, _ = file.WriteString(line)
}

func compactJSON(text string) (string, error) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
