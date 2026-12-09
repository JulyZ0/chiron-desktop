package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

type ToolHandler struct {
	python *engine.PythonClient
}

func NewToolHandler(python *engine.PythonClient, _ *auth.Authenticator) *ToolHandler {
	return &ToolHandler{python: python}
}

func (h *ToolHandler) ListTools(w http.ResponseWriter, r *http.Request) {
	type toolInfo struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
		Source      string          `json:"source,omitempty"`
	}
	result := make([]toolInfo, 0)
	if h.python != nil && h.python.IsConnected() {
		var py struct {
			Tools []struct {
				Function struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					Parameters  json.RawMessage `json:"parameters"`
				} `json:"function"`
				Source string `json:"source"`
			} `json:"tools"`
		}
		if err := h.python.GetJSON(r.Context(), "/v1/tools", &py); err == nil {
			for _, t := range py.Tools {
				result = append(result, toolInfo{
					Name:        t.Function.Name,
					Description: t.Function.Description,
					Parameters:  t.Function.Parameters,
					Source:      t.Source,
				})
			}
		} else {
			slog.Warn("tool list: python fallback failed", "error", err)
		}
	}
	OK(w, map[string]interface{}{"tools": result})
}

const toolOutputMaxBytes = 256 * 1024

// truncateToolOutput 按字节截断工具输出，但不切断多字节字符。
//
// **当前状态：本函数只被 `recordToolCall` 调用，而 `recordToolCall` 自身
// 未被任何代码调用**——所以整条链是「已迁移、未接线」。`golangci-lint
// --enable=unused` 会同时报出这三个符号（`toolOutputMaxBytes`、
// 本函数、`recordToolCall`），因为它的 unused 检查是**传递性**的。
//
// 真正的使用方是工具执行路径（Python 的 `api/tools.py` 里每次工具调用后
// 写 `tool_calls` 表），那一层属于组装层，尚未迁移。
//
// 保留的理由：`recordToolCall` 做的是「把一次工具调用写进数据库」，那是
// 必需功能不是可选装饰。删掉它等于把这条链整个丢掉。
func truncateToolOutput(s string, limit int) (string, int) {
	original := len(s)
	if limit <= 0 || original <= limit {
		return s, original
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	marker := fmt.Sprintf(
		"\n\n[... output truncated: %d bytes total, showing first %d bytes. "+
			"Re-run the tool with a narrower scope if you need the rest.]",
		original, cut,
	)
	return s[:cut] + marker, original
}

func recordToolCall(r *http.Request, toolName string, input map[string]interface{}, sessionID string, output map[string]interface{}, execErr error, elapsed time.Duration) string {
	inputJSON, err := json.Marshal(input)
	if err != nil {
		slog.Warn("record tool call: marshal input failed", "tool", toolName, "error", err)
		inputJSON = []byte("{}")
	}
	outputStr := ""
	if output != nil {
		if out, ok := output["output"]; ok {
			outputStr = fmt.Sprintf("%v", out)
		} else {
			outJSON, err := json.Marshal(output)
			if err != nil {
				slog.Warn("record tool call: marshal output failed", "tool", toolName, "error", err)
			} else {
				outputStr = string(outJSON)
			}
		}
	}
	if execErr != nil {
		outputStr = execErr.Error()
	}

	outputStr, outputBytes := truncateToolOutput(outputStr, toolOutputMaxBytes)
	if outputBytes > toolOutputMaxBytes {
		slog.Warn("tool output truncated before persist",
			"tool", toolName, "bytes", outputBytes, "limit", toolOutputMaxBytes)
	}

	durationMs := elapsed.Milliseconds()

	id := fmt.Sprintf("tc_%d", time.Now().UnixNano())

	_, err = db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO tool_calls (id, session_id, tool_name, input, output, output_bytes, is_error, duration_ms, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())`,
		id, nullableStr(sessionID), toolName, string(inputJSON), outputStr, outputBytes, execErr != nil, durationMs)
	if err != nil {
		slog.Warn("record tool call failed", "error", err)
		return ""
	}
	return id
}
