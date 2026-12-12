package api

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

type ToolHandler struct {
	python *engine.UpstreamClient
}

func NewToolHandler(python *engine.UpstreamClient, _ *auth.Authenticator) *ToolHandler {
	return &ToolHandler{python: python}
}

// toolInfo 是 `/v1/tools` 的条目形状（前端按这几个字段渲染）。
type toolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Source      string          `json:"source,omitempty"`
}

// ListTools 列出工具。
//
// 两条路：
//
//	引擎可达   → 转发 `/v1/tools`（引擎运行时才有 deployment / skill 两类工具）
//	引擎不可达 → 用 Go 内置目录（`internal/tools.Catalog`）回答
//
// 第二条是 P7-2 的第一步：在此之前引擎不在时这里返回**空列表**，
// 前端会显示「没有工具」。现在至少 builtin 的 61 个工具是可见的，
// 而且与 Python 侧的描述、参数 schema 逐字段一致（有比对测试守着）。
//
// 等 deployment / skill 两类工具在 Go 侧落地，这条路就可以整段接管。
func (h *ToolHandler) ListTools(w http.ResponseWriter, r *http.Request) {
	result := make([]toolInfo, 0, 64)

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
			OK(w, map[string]interface{}{"tools": result})
			return
		} else {
			slog.Warn("tool list: python fallback failed", "error", err)
		}
	}

	local, err := tools.ToOpenAITools()
	if err != nil {
		slog.Error("tool list: 内置目录不可用", "error", err)
		OK(w, map[string]interface{}{"tools": result})
		return
	}
	for _, item := range local {
		result = append(result, toolInfo{
			Name:        item.Function.Name,
			Description: item.Function.Description,
			Parameters:  item.Function.Parameters,
			Source:      item.Source,
		})
	}
	OK(w, map[string]interface{}{"tools": result})
}
