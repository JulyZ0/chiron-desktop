package api


import (
	"bytes"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

var spaReservedPrefixes = []string{
	"/v1",
	"/docs",
	"/health",
	"/healthz",
	"/ready",
	"/readyz",
	"/metrics",
	"/search",
	"/submit",
	"/cancel",
	"/events",
	"/media",
	"/ws",
}

func isReservedAPIPath(p string) bool {
	for _, prefix := range spaReservedPrefixes {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func newSPAHandler(root string) (http.Handler, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, os.ErrInvalid
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	index, err := os.ReadFile(filepath.Join(abs, "index.html"))
	if err != nil {
		return nil, err
	}
	var indexMod time.Time
	if st, statErr := os.Stat(filepath.Join(abs, "index.html")); statErr == nil {
		indexMod = st.ModTime()
	}
	index = withRootBase(index)

	fsys := os.DirFS(abs)
	fileServer := http.FileServerFS(fsys)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			NotFound(w, "not found")
			return
		}

		reqPath := r.URL.Path
		if isReservedAPIPath(reqPath) {
			NotFound(w, "not found")
			return
		}

		clean := strings.TrimPrefix(path.Clean("/"+reqPath), "/")
		if clean != "" && fs.ValidPath(clean) && !isHiddenPath(clean) {
			if st, statErr := fs.Stat(fsys, clean); statErr == nil && !st.IsDir() {
				fileServer.ServeHTTP(w, r)
				return
			}
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "index.html", indexMod, bytes.NewReader(index))
	}), nil
}

func withRootBase(index []byte) []byte {
	lower := bytes.ToLower(index)
	if bytes.Contains(lower, []byte("<base ")) {
		return index
	}
	head := bytes.Index(lower, []byte("<head>"))
	if head < 0 {
		return index
	}
	insertAt := head + len("<head>")
	out := make([]byte, 0, len(index)+len(`<base href="/">`))
	out = append(out, index[:insertAt]...)
	out = append(out, []byte(`<base href="/">`)...)
	out = append(out, index[insertAt:]...)
	return out
}

func isHiddenPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func mountSPA(mux *http.ServeMux, root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	h, err := newSPAHandler(root)
	if err != nil {
		slog.Warn("web root configured but unusable; SPA hosting disabled",
			"web_root", root, "error", err)
		return false
	}
	mux.Handle("/", h)
	slog.Info("SPA hosting enabled", "web_root", root)
	return true
}
