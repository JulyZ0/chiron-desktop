package api


import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func (h *AdminHandler) ListEngines(w http.ResponseWriter, r *http.Request) {
	instances, err := engine.ListLiveInstances(r.Context(), db.Redis)
	if err != nil {
		JSONWithCode(w, http.StatusServiceUnavailable, CodeServiceUnavailable, nil, "engine registry unavailable")
		return
	}
	OK(w, map[string]interface{}{
		"instances": instances,
		"count":     len(instances),
	})
}
