package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 媒体库链路测试（上传 → 列表 → 读取/预览 → 删除，外加 chunk 上传、复制、分享、标签）。
//
// 需要真库：`media_assets` 的读写全在 SQL 里，mock 掉等于不测。
// 与 internal/db 的真库测试同一个开关：
//
//	CHIRON_TEST_PG_DSN='postgres://user:pass@127.0.0.1:5432/chiron?sslmode=disable' \
//	  go test ./internal/api/ -run TestMediaLibrary -count=1
//
// 未设置时跳过（`go test ./internal/api/` 仍然是绿的）。
// 存储根用 t.TempDir()，不碰真实媒体目录。
const (
	mediaTestTenantID int16  = 32001
	mediaTestUserID   string = "11111111-2222-3333-4444-555555555555"
)

type mediaTestServer struct {
	t     *testing.T
	mux   *http.ServeMux
	root  string
	store *storage.AtomicStore
	h     *MediaHandler
}

func mediaTestDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("CHIRON_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("未设置 CHIRON_TEST_PG_DSN，跳过媒体库真库测试")
	}
	return dsn
}

func mediaTestClaims() *auth.Claims {
	return &auth.Claims{UserID: mediaTestUserID, TenantID: mediaTestTenantID, Role: "owner"}
}

// newMediaTestServer 用真实路由表 + 真实 handler 组装一棵媒体子树。
//
// 鉴权不放松：authMW 复制 AuthMiddleware 的做法（把 claims 放进 context，
// 并带上租户上下文），没有 claims 时照样 401 —— 见 TestMediaRoutesRequireAuth。
func newMediaTestServer(t *testing.T) *mediaTestServer {
	t.Helper()
	dsn := mediaTestDSN(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("连接测试库失败：%v", err)
	}
	if pingErr := pool.Ping(ctx); pingErr != nil {
		pool.Close()
		t.Fatalf("测试库 ping 失败：%v", pingErr)
	}
	t.Cleanup(pool.Close)

	db.PoolMu.Lock()
	prevPool := db.Pool
	db.Pool = pool
	db.PoolMu.Unlock()
	t.Cleanup(func() {
		db.PoolMu.Lock()
		db.Pool = prevPool
		db.PoolMu.Unlock()
	})

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
			t.Fatalf("准备测试数据失败（%s）：%v", sql, err)
		}
	}
	exec(`INSERT INTO tenants (id, name, status) VALUES ($1, 'media-test', 'active')
	      ON CONFLICT (id) DO NOTHING`, mediaTestTenantID)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM media_assets WHERE tenant_id = $1`, mediaTestTenantID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM uploads WHERE tenant_id = $1`, mediaTestTenantID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenants WHERE id = $1`, mediaTestTenantID)
	})
	exec(`DELETE FROM media_assets WHERE tenant_id = $1`, mediaTestTenantID)
	exec(`DELETE FROM uploads WHERE tenant_id = $1`, mediaTestTenantID)

	root := t.TempDir()
	store := storage.NewAtomicStore(storage.NewLocalStore(root))
	mediaRoot := filepath.Join(root, "media")

	claims := mediaTestClaims()
	authMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := auth.WithClaims(r.Context(), claims)
			next.ServeHTTP(w, r.WithContext(withTenantCtx(ctx, claims)))
		})
	}
	passMW := func(next http.Handler) http.Handler { return next }

	h := NewMediaHandler(store, nil)
	h.SetMediaRoot(mediaRoot)

	mux := http.NewServeMux()
	registerMediaRoutes(mux, h, authMW, passMW, root)
	NewUploadHandler(nil, root, store).RegisterRoutes(mux, authMW, passMW)

	return &mediaTestServer{t: t, mux: mux, root: root, store: store, h: h}
}

func (s *mediaTestServer) do(req *http.Request) *httptest.ResponseRecorder {
	s.t.Helper()
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	return w
}

func (s *mediaTestServer) get(path string) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.do(httptest.NewRequest(http.MethodGet, path, nil))
}

func (s *mediaTestServer) doJSON(method, path, body string) *httptest.ResponseRecorder {
	s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return s.do(req)
}

// uploadMultipart 走 POST /v1/media/upload（前端 <50MB 的内联上传路径）。
func (s *mediaTestServer) uploadMultipart(name string, content []byte, fields map[string]string) (assetID, fileURL string, w *httptest.ResponseRecorder) {
	s.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		s.t.Fatalf("构造 multipart 失败：%v", err)
	}
	if _, err := part.Write(content); err != nil {
		s.t.Fatalf("写 multipart 失败：%v", err)
	}
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/media/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp := s.do(req)
	if resp.Code != http.StatusOK {
		s.t.Fatalf("上传 %s 失败：%d %s", name, resp.Code, resp.Body.String())
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			ID      string `json:"id"`
			FileURL string `json:"file_url"`
			Type    string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		s.t.Fatalf("解析上传响应失败：%v（%s）", err, resp.Body.String())
	}
	if !payload.Success || payload.Data.ID == "" || payload.Data.FileURL == "" {
		s.t.Fatalf("上传响应不完整：%s", resp.Body.String())
	}
	return payload.Data.ID, payload.Data.FileURL, resp
}

type mediaListItem struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	FileURL  string   `json:"file_url"`
	MimeType string   `json:"mime_type"`
	Tags     []string `json:"tags"`
	Size     int64    `json:"size"`
}

func (s *mediaTestServer) list(query string) (items []mediaListItem, total int64, w *httptest.ResponseRecorder) {
	s.t.Helper()
	path := "/v1/media"
	if query != "" {
		path += "?" + query
	}
	resp := s.get(path)
	if resp.Code != http.StatusOK {
		s.t.Fatalf("列表失败：%d %s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Items []mediaListItem `json:"items"`
			Total int64           `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		s.t.Fatalf("解析列表响应失败：%v（%s）", err, resp.Body.String())
	}
	return payload.Data.Items, payload.Data.Total, resp
}

func (s *mediaTestServer) filesOnDisk() []string {
	s.t.Helper()
	var files []string
	_ = filepath.Walk(s.root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	return files
}

var testPNG = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("media-bytes"), 32)...)

// TestMediaLibraryLifecycle 覆盖用户报障的主链路：上传 → 列表 → 读取/预览 → 删除。
func TestMediaLibraryLifecycle(t *testing.T) {
	s := newMediaTestServer(t)

	if _, total, wr := s.list(""); total != 0 {
		t.Fatalf("初始应为空，实际 total=%d（%s）", total, wr.Body.String())
	}

	assetID, fileURL, _ := s.uploadMultipart("lifecycle.png", testPNG, map[string]string{"category": "test"})
	if !strings.HasPrefix(fileURL, "/media/") {
		t.Fatalf("file_url 应当是 /media/ 开头的相对键，实际 %q", fileURL)
	}

	// 上传后的字节必须真的落在媒体根下（否则列表能出、预览永远 404）。
	relKey := strings.TrimPrefix(fileURL, "/")
	fullPath := filepath.Join(s.root, filepath.FromSlash(relKey))
	if got, err := os.ReadFile(fullPath); err != nil {
		t.Fatalf("媒体文件没有落到 %s：%v（磁盘：%v）", fullPath, err, s.filesOnDisk())
	} else if !bytes.Equal(got, testPNG) {
		t.Fatalf("落盘字节与上传不一致：%d vs %d", len(got), len(testPNG))
	}

	items, total, wr := s.list("")
	if total != 1 || len(items) != 1 {
		t.Fatalf("列表应有 1 条，实际 total=%d items=%d（%s）", total, len(items), wr.Body.String())
	}
	if items[0].ID != assetID || items[0].MimeType != "image/png" || items[0].Size != int64(len(testPNG)) {
		t.Fatalf("列表字段与上传不一致：%+v", items[0])
	}

	// 预览/下载：直链下载必须原样吐字节。
	dl := s.get("/v1/media/" + assetID + "/download")
	if dl.Code != http.StatusOK {
		t.Fatalf("下载失败：%d %s", dl.Code, dl.Body.String())
	}
	if !bytes.Equal(dl.Body.Bytes(), testPNG) {
		t.Fatalf("下载字节不一致：%d vs %d", dl.Body.Len(), len(testPNG))
	}
	if ct := dl.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("下载 Content-Type 应为 image/png，实际 %q", ct)
	}
	if cd := dl.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Fatalf("图片应当 inline 预览，实际 %q", cd)
	}

	// 删除：行与文件都要消失。
	del := s.do(httptest.NewRequest(http.MethodDelete, "/v1/media/"+assetID, nil))
	if del.Code != http.StatusOK {
		t.Fatalf("删除失败：%d %s", del.Code, del.Body.String())
	}
	if _, err := os.Stat(fullPath); !os.IsNotExist(err) {
		t.Fatalf("删除后文件仍在：%v", err)
	}
	if _, total, wr := s.list(""); total != 0 {
		t.Fatalf("删除后列表应为空，实际 total=%d（%s）", total, wr.Body.String())
	}
	if again := s.get("/v1/media/" + assetID + "/download"); again.Code != http.StatusNotFound {
		t.Fatalf("删除后下载应 404，实际 %d %s", again.Code, again.Body.String())
	}
}

// TestMediaSignedAndSharedURLServeBytes 覆盖预览用的签名直链与本地模式分享链接。
func TestMediaSignedAndSharedURLServeBytes(t *testing.T) {
	s := newMediaTestServer(t)
	t.Setenv("MEDIA_SIGN_SECRET", "")
	t.Setenv("APP_SECRET", "media-test-app-secret-0123456789abcdef")

	assetID, _, _ := s.uploadMultipart("signed.png", testPNG, nil)

	sign := s.do(httptest.NewRequest(http.MethodPost, "/v1/media/"+assetID+"/sign", nil))
	if sign.Code != http.StatusOK {
		t.Fatalf("签名失败：%d %s", sign.Code, sign.Body.String())
	}
	var signed struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(sign.Body.Bytes(), &signed); err != nil || signed.Data.URL == "" {
		t.Fatalf("签名响应异常：%s", sign.Body.String())
	}
	if !strings.HasPrefix(signed.Data.URL, "/media/s/") {
		t.Fatalf("签名 URL 形状不对：%q", signed.Data.URL)
	}
	fetched := s.get(signed.Data.URL)
	if fetched.Code != http.StatusOK {
		t.Fatalf("签名 URL 取不到字节：%d %s", fetched.Code, fetched.Body.String())
	}
	if !bytes.Equal(fetched.Body.Bytes(), testPNG) {
		t.Fatalf("签名 URL 返回字节不一致：%d vs %d", fetched.Body.Len(), len(testPNG))
	}

	// 篡改签名必须被拒（改一个字），避免「分享链接」变成越权读。
	tampered := strings.Replace(signed.Data.URL, "sig=", "sig=0", 1)
	if resp := s.get(tampered); resp.Code != http.StatusForbidden {
		t.Fatalf("篡改签名应当 403，实际 %d %s", resp.Code, resp.Body.String())
	}

	// 本地存储（非 S3）也要能分享：以前这里直接 400。
	share := s.doJSON(http.MethodPost, "/v1/media/"+assetID+"/share", `{"expires_in_seconds":600}`)
	if share.Code != http.StatusOK {
		t.Fatalf("本地模式分享失败：%d %s", share.Code, share.Body.String())
	}
	var shared struct {
		Data struct {
			URL       string `json:"url"`
			ExpiresAt string `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(share.Body.Bytes(), &shared); err != nil || shared.Data.URL == "" {
		t.Fatalf("分享响应异常：%s", share.Body.String())
	}
	if got := s.get(shared.Data.URL); got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), testPNG) {
		t.Fatalf("分享链接取不到字节：%d %s", got.Code, got.Body.String())
	}
}

// TestMediaChunkUploadCopyAndTags 覆盖前端媒体页实际用的 chunk 上传、复制与标签筛选。
func TestMediaChunkUploadCopyAndTags(t *testing.T) {
	s := newMediaTestServer(t)
	t.Setenv("APP_SECRET", "media-test-app-secret-0123456789abcdef")

	// 1) chunk 上传（POST /v1/uploads → PUT chunks → complete）。
	initResp := s.doJSON(http.MethodPost, "/v1/uploads", fmt.Sprintf(
		`{"name":"chunked.png","size":%d,"mime_type":"image/png","purpose":"media","parent_id":""}`,
		len(testPNG)))
	if initResp.Code != http.StatusOK {
		t.Fatalf("初始化分片上传失败：%d %s", initResp.Code, initResp.Body.String())
	}
	var initPayload struct {
		Data struct {
			UploadID string `json:"upload_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(initResp.Body.Bytes(), &initPayload); err != nil || initPayload.Data.UploadID == "" {
		t.Fatalf("初始化响应异常：%s", initResp.Body.String())
	}
	uploadID := initPayload.Data.UploadID

	chunkReq := httptest.NewRequest(http.MethodPut, "/v1/uploads/"+uploadID+"/chunks/0", bytes.NewReader(testPNG))
	chunkReq.Header.Set("Content-Type", "application/octet-stream")
	if resp := s.do(chunkReq); resp.Code != http.StatusOK {
		t.Fatalf("上传分片失败：%d %s", resp.Code, resp.Body.String())
	}
	complete := s.do(httptest.NewRequest(http.MethodPost, "/v1/uploads/"+uploadID+"/complete", nil))
	if complete.Code != http.StatusOK {
		t.Fatalf("完成分片上传失败：%d %s", complete.Code, complete.Body.String())
	}
	var done struct {
		Data struct {
			AssetID string `json:"asset_id"`
			FileURL string `json:"file_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(complete.Body.Bytes(), &done); err != nil {
		t.Fatalf("解析完成响应失败：%v（%s）", err, complete.Body.String())
	}
	if done.Data.AssetID == "" || done.Data.FileURL == "" {
		t.Fatalf("分片上传没有生成媒体资产：%s", complete.Body.String())
	}
	chunkedID := done.Data.AssetID

	// 2) 复制
	copyResp := s.doJSON(http.MethodPost, "/v1/media/copy", fmt.Sprintf(`{"ids":["%s"],"parent_id":""}`, chunkedID))
	if copyResp.Code != http.StatusOK {
		t.Fatalf("复制失败：%d %s", copyResp.Code, copyResp.Body.String())
	}
	var copied struct {
		Data struct {
			IDs   []string `json:"ids"`
			Count int      `json:"count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(copyResp.Body.Bytes(), &copied); err != nil || len(copied.Data.IDs) == 0 {
		t.Fatalf("复制响应异常：%s", copyResp.Body.String())
	}
	copiedID := copied.Data.IDs[0]
	if got := s.get("/v1/media/" + copiedID + "/download"); got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), testPNG) {
		t.Fatalf("复制出来的资产读不到字节：%d %s", got.Code, got.Body.String())
	}

	// 3) 标签：改标签曾经 500（[]string 写 varchar），筛选也漏掉单标签行。
	if resp := s.doJSON(http.MethodPut, "/v1/media/"+chunkedID, `{"tags":["alpha","beta"]}`); resp.Code != http.StatusOK {
		t.Fatalf("改标签失败：%d %s", resp.Code, resp.Body.String())
	}
	if resp := s.doJSON(http.MethodPut, "/v1/media/"+copiedID, `{"tags":["solo"]}`); resp.Code != http.StatusOK {
		t.Fatalf("改标签失败：%d %s", resp.Code, resp.Body.String())
	}
	if items, total, wr := s.list("tags=alpha"); total != 1 || len(items) != 1 || items[0].ID != chunkedID {
		t.Fatalf("按 alpha 筛选应命中 1 条，实际 total=%d（%s）", total, wr.Body.String())
	}
	if items, total, wr := s.list("tags=solo"); total != 1 || len(items) != 1 || items[0].ID != copiedID {
		t.Fatalf("单标签行必须能被筛出来，实际 total=%d（%s）", total, wr.Body.String())
	}
	if _, total, wr := s.list("tags=nope"); total != 0 {
		t.Fatalf("不存在的标签不应命中，实际 total=%d（%s）", total, wr.Body.String())
	}

	// 4) 改标签不能把 size/name 等其它字段带坏
	items, _, _ := s.list("")
	for _, item := range items {
		if item.Size != int64(len(testPNG)) {
			t.Fatalf("资产 %s 的 size 被改坏：%d", item.ID, item.Size)
		}
	}
	if got := s.get("/v1/media/" + chunkedID + "/download"); got.Code != http.StatusOK {
		t.Fatalf("改标签后下载失败：%d %s", got.Code, got.Body.String())
	}

	// 5) 删除分片上传的资产：它的 file_path 是「相对媒体根」的老格式
	//    （`<tenant>/<id>/<name>`），删除时必须仍然命中磁盘文件，不能留孤儿。
	chunkedPath := filepath.Join(s.root, filepath.FromSlash(strings.TrimPrefix(done.Data.FileURL, "/")))
	if _, err := os.Stat(chunkedPath); err != nil {
		t.Fatalf("分片上传的文件不在预期位置 %s：%v（磁盘：%v）", chunkedPath, err, s.filesOnDisk())
	}
	if resp := s.do(httptest.NewRequest(http.MethodDelete, "/v1/media/"+chunkedID, nil)); resp.Code != http.StatusOK {
		t.Fatalf("删除分片上传资产失败：%d %s", resp.Code, resp.Body.String())
	}
	if _, err := os.Stat(chunkedPath); !os.IsNotExist(err) {
		t.Fatalf("删除后老格式路径的文件仍在磁盘上：%v", err)
	}

	// 6) 复制出来的资产删除后同样不留文件
	copiedItems, _, _ := s.list("tags=solo")
	if len(copiedItems) != 1 {
		t.Fatalf("复制的资产应当还在：%v", copiedItems)
	}
	if resp := s.do(httptest.NewRequest(http.MethodDelete, "/v1/media/"+copiedItems[0].ID, nil)); resp.Code != http.StatusOK {
		t.Fatalf("删除复制资产失败：%d %s", resp.Code, resp.Body.String())
	}
	if _, total, wr := s.list(""); total != 0 {
		t.Fatalf("清空后列表应为空，实际 total=%d（%s）", total, wr.Body.String())
	}
	if files := s.filesOnDisk(); len(files) != 0 {
		t.Fatalf("删除后媒体根下不应再有文件：%v", files)
	}
}

// TestMediaRoutesRequireAuth 确认路由本身挂了鉴权（不为了测试放宽）。
func TestMediaRoutesRequireAuth(t *testing.T) {
	// 不需要库：要求 401 的分支在查库之前就返回。
	mux := http.NewServeMux()
	passMW := func(next http.Handler) http.Handler { return next }
	h := NewMediaHandler(storage.NewAtomicStore(storage.NewLocalStore(t.TempDir())), nil)
	h.SetMediaRoot(filepath.Join(t.TempDir(), "media"))
	registerMediaRoutes(mux, h, passMW, passMW, t.TempDir())

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/media"},
		{http.MethodPost, "/v1/media/upload"},
		{http.MethodGet, "/v1/media?page=1"},
		{http.MethodDelete, "/v1/media/00000000-0000-0000-0000-000000000000"},
		{http.MethodPost, "/v1/media/00000000-0000-0000-0000-000000000000/sign"},
		{http.MethodPost, "/v1/media/00000000-0000-0000-0000-000000000000/share"},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s 应当 401，实际 %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

// TestMediaSignedURLEscapesAssetIDPath 确认签名 URL 的扩展名不会被当成资产 ID 的一部分。
func TestMediaSignedURLEscapesAssetIDPath(t *testing.T) {
	s := newMediaTestServer(t)
	t.Setenv("APP_SECRET", "media-test-app-secret-0123456789abcdef")
	assetID, _, _ := s.uploadMultipart("name with space.png", testPNG, nil)

	u, err := url.Parse("/v1/media/" + assetID + "/sign")
	if err != nil {
		t.Fatalf("构造路径失败：%v", err)
	}
	sign := s.do(httptest.NewRequest(http.MethodPost, u.String(), nil))
	if sign.Code != http.StatusOK {
		t.Fatalf("签名失败：%d %s", sign.Code, sign.Body.String())
	}
	var signed struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(sign.Body.Bytes(), &signed); err != nil {
		t.Fatalf("解析签名响应失败：%v", err)
	}
	if !strings.Contains(signed.Data.URL, "&u=") {
		t.Fatalf("签名 URL 缺少用户参数：%q", signed.Data.URL)
	}
	if got := s.get(signed.Data.URL); got.Code != http.StatusOK {
		t.Fatalf("带扩展名的签名 URL 取不到字节：%d %s", got.Code, got.Body.String())
	}
}
