package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/market"
)

type MarketSourceHandler struct {
	svc *market.Service
}

func NewMarketSourceHandler(svc *market.Service) *MarketSourceHandler {
	return &MarketSourceHandler{svc: svc}
}

func marketUserID(r *http.Request) string {
	if claims := auth.GetClaims(r.Context()); claims != nil {
		return claims.UserID
	}
	return ""
}

type sourceLimits struct {
	RemoteEnabled    bool `json:"remote_enabled"`
	AllowUserSources bool `json:"allow_user_sources"`
	AllowRemoteMCP   bool `json:"allow_remote_mcp"`
	MaxSources       int  `json:"max_sources"`
}

type sourcesResponse struct {
	Sources []market.Source `json:"sources"`
	Limits  sourceLimits    `json:"limits"`
}

func (h *MarketSourceHandler) List(w http.ResponseWriter, r *http.Request) {
	userID := marketUserID(r)
	cfg := h.svc.Config()
	OK(w, sourcesResponse{
		Sources: h.svc.ResolveSources(userID),
		Limits: sourceLimits{
			RemoteEnabled:    cfg.RemoteEnabled,
			AllowUserSources: cfg.AllowUserSources,
			AllowRemoteMCP:   cfg.AllowRemoteMCP,
			MaxSources:       cfg.MaxSourcesNormalized(),
		},
	})
}

func (h *MarketSourceHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID := marketUserID(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	var body struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	src, err := h.svc.AddUserSource(r.Context(), userID, body.URL, body.Name)
	if err != nil {
		writeSourceError(w, err)
		return
	}
	Created(w, src)
}

func (h *MarketSourceHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID := marketUserID(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		BadRequest(w, "source id is required")
		return
	}
	if err := h.svc.RemoveUserSource(r.Context(), userID, id); err != nil {
		writeSourceError(w, err)
		return
	}
	OK(w, map[string]interface{}{"deleted": id})
}

func writeSourceError(w http.ResponseWriter, err error) {
	var srcErr *market.SourceError
	switch {
	case errors.Is(err, market.ErrUserSourcesDisabled):
		Forbidden(w, "user sources are disabled by the administrator")
	case errors.Is(err, market.ErrTooManySources):
		JSONWithCode(w, http.StatusConflict, CodeQuotaExceeded,
			map[string]interface{}{"limit": market.DefaultMaxSources},
			"market source limit reached")
	case errors.Is(err, market.ErrSourceNotRemovable):
		Forbidden(w, "only user sources can be removed")
	case errors.Is(err, market.ErrSourceStoreUnavailable):
		InternalError(w, "market source store unavailable")
	case errors.As(err, &srcErr):
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest,
			map[string]interface{}{"reason": srcErr.Code}, srcErr.Detail())
	default:
		InternalError(w, "market source operation failed")
	}
}
