package api

import (
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/market"
)

type MarketHandler struct {
	svc     *market.Service
	sources *MarketSourceHandler
}

func NewMarketHandler(svc *market.Service) *MarketHandler {
	return &MarketHandler{svc: svc, sources: NewMarketSourceHandler(svc)}
}

func (h *MarketHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/market/catalog", authMW(rlMW(http.HandlerFunc(h.Catalog))))
	mux.Handle("GET /v1/market/items/{source}/{id}", authMW(rlMW(http.HandlerFunc(h.Item))))

	mux.Handle("GET /v1/market/sources", authMW(rlMW(http.HandlerFunc(h.sources.List))))
	mux.Handle("POST /v1/market/sources", authMW(rlMW(http.HandlerFunc(h.sources.Create))))
	mux.Handle("DELETE /v1/market/sources/{id}", authMW(rlMW(http.HandlerFunc(h.sources.Delete))))
}

type catalogResponse struct {
	Items    []market.Item    `json:"items"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"page_size"`
	Sources  []market.Source  `json:"sources"`
	Warnings []market.Warning `json:"warnings,omitempty"`
}

func (h *MarketHandler) Catalog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	var kind market.Kind
	if raw := strings.TrimSpace(q.Get("kind")); raw != "" {
		parsed, err := market.ParseKind(raw)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		kind = parsed
	}

	snap := h.svc.LoadFor(r.Context(), marketUserID(r))
	filtered := market.Filter(snap.Items, market.Query{
		Kind:   kind,
		Q:      q.Get("q"),
		Tag:    q.Get("tag"),
		Source: strings.TrimSpace(q.Get("source")),
	})

	page, pageSize := parsePagination(q)
	start := (page - 1) * pageSize
	items := []market.Item{}
	if start < len(filtered) {
		end := start + pageSize
		if end > len(filtered) {
			end = len(filtered)
		}
		items = filtered[start:end]
	}

	OK(w, catalogResponse{
		Items:    items,
		Total:    len(filtered),
		Page:     page,
		PageSize: pageSize,
		Sources:  snap.Sources,
		Warnings: snap.Warnings,
	})
}

func (h *MarketHandler) Item(w http.ResponseWriter, r *http.Request) {
	source := strings.TrimSpace(r.PathValue("source"))
	id := r.PathValue("id")
	if source == "" || id == "" {
		BadRequest(w, "source and id are required")
		return
	}

	snap := h.svc.LoadFor(r.Context(), marketUserID(r))
	it, ok := market.Find(snap.Items, source, id)
	if !ok {
		NotFound(w, "market item not found: "+source+"/"+id)
		return
	}
	OK(w, map[string]interface{}{
		"item":     it,
		"warnings": snap.Warnings,
	})
}
