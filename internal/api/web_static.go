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
	return newSPAHandlerFS(os.DirFS(abs))
}

// newSPAHandlerFS 是 SPA 回退的核心，源可以是任意 fs.FS：
// 目录（web_root）或二进制内嵌的 dist（桌面版的分享页就靠这条路径）。
func newSPAHandlerFS(fsys fs.FS) (http.Handler, error) {
	if fsys == nil {
		return nil, os.ErrInvalid
	}
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return nil, err
	}
	var indexMod time.Time
	if st, statErr := fs.Stat(fsys, "index.html"); statErr == nil {
		indexMod = st.ModTime()
	}
	index = withRootBase(index)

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

// SPAOnFS 把 SPA 回退挂在 next 外面：API 保留前缀交给 next，其余走静态/深链回退。
//
// 桌面版没有 web_root 目录 —— 前端产物嵌在壳的二进制里（cmd/chiron-desktop/dist），
// 网关又是同进程起在 127.0.0.1:<PORT> 上的。分享链接 /s/<token> 只存在于前端路由，
// 不挂这层回退的话它就是 404（用户报告的「点开 404 或空白」）：从浏览器打开分享
// 链接时命中的是网关，不是 WebView 里的资源服务器。
//
// 注入 <base href="/"> 的原因同样在这里：桌面产物用 vite base './' 构建，
// 深链 /s/<token> 下相对路径会解析到 /s/assets/... 而 404。
func SPAOnFS(next http.Handler, fsys fs.FS) (http.Handler, error) {
	spa, err := newSPAHandlerFS(fsys)
	if err != nil {
		return nil, err
	}
	if next == nil {
		return spa, nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isReservedAPIPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		spa.ServeHTTP(w, r)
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
