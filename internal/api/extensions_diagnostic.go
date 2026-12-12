package api

import (
	"context"
	"net/http"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/market"
)

const extensionsDiagTimeout = 3 * time.Second

type engineExtensionsPayload struct {
	Extensions         []market.ExtensionDescriptor `json:"extensions"`
	Count              int                          `json:"count"`
	BySource           map[string]int               `json:"by_source"`
	KnownProvides      []string                     `json:"known_provides"`
	ExecutableProvides []string                     `json:"executable_provides"`
	Detail             string                       `json:"detail"`
}

type extensionsEngineState struct {
	Reachable          bool     `json:"reachable"`
	Detail             string   `json:"detail"`
	KnownProvides      []string `json:"known_provides"`
	ExecutableProvides []string `json:"executable_provides"`
}

type extensionsDiagResponse struct {
	GeneratedAt int64                        `json:"generated_at"`
	Engine      extensionsEngineState        `json:"engine"`
	Extensions  []market.ExtensionDescriptor `json:"extensions"`
	Counts      map[string]int               `json:"counts"`
	Warnings    []string                     `json:"warnings"`
}

type extensionsDiagnosticHandler struct {
	py      *engine.UpstreamClient
	catalog func() []market.Item
}

func (h *AdminHandler) GetExtensionsDiagnostic(w http.ResponseWriter, r *http.Request) {
	(&extensionsDiagnosticHandler{
		py:      h.upstreamClient,
		catalog: market.BuiltinItems,
	}).Get(w, r)
}

func (h *extensionsDiagnosticHandler) Get(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), extensionsDiagTimeout)
	defer cancel()

	out := extensionsDiagResponse{
		GeneratedAt: time.Now().Unix(),
		Extensions:  []market.ExtensionDescriptor{},
		Counts:      map[string]int{},
		Warnings:    []string{},
	}

	var payload engineExtensionsPayload
	if h.py == nil {
		out.Engine.Detail = "引擎客户端未配置，无法读取部署级与内置扩展"
	} else if err := h.py.GetJSON(ctx, "/internal/diagnostics/extensions", &payload); err != nil {
		out.Engine.Detail = "读取引擎扩展描述失败：" + truncErr(err, 200)
	} else {
		out.Engine.Reachable = true
		out.Engine.Detail = payload.Detail
		out.Engine.KnownProvides = payload.KnownProvides
		out.Engine.ExecutableProvides = payload.ExecutableProvides
		out.Extensions = append(out.Extensions, payload.Extensions...)
	}

	if h.catalog != nil {
		out.Extensions = append(out.Extensions, market.DescriptorsFromItems(h.catalog())...)
	}

	out.Counts["total"] = len(out.Extensions)
	for _, d := range out.Extensions {
		out.Counts["source:"+d.Source]++
		if d.Executable {
			out.Counts["executable"]++
		} else {
			out.Counts["declarative"]++
		}
	}

	if out.Engine.Reachable {
		for _, p := range out.Engine.ExecutableProvides {
			if !containsString(market.KnownProvides, p) {
				out.Warnings = append(out.Warnings,
					"引擎声明的可执行能力不在网关已知集合内："+p+"（两侧枚举已漂移）")
			}
		}
	}

	OK(w, out)
}
