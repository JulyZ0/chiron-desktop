package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/storage"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

func newTestBlobStore(t *testing.T) *storage.AtomicStore {
	t.Helper()
	return storage.NewAtomicStore(storage.NewLocalStore(t.TempDir()))
}

func TestImportMarketDocumentValidatesRequest(t *testing.T) {
	store := newTestBlobStore(t)
	cases := []struct {
		name string
		req  MarketKBImportRequest
		want string
	}{
		{"缺 kb", MarketKBImportRequest{UserID: "u", Name: "n", URL: "https://x"}, "invalid_request"},
		{"缺 user", MarketKBImportRequest{KBID: "k", Name: "n", URL: "https://x"}, "invalid_request"},
		{"缺 name", MarketKBImportRequest{KBID: "k", UserID: "u", URL: "https://x"}, "invalid_request"},
		{"缺 url", MarketKBImportRequest{KBID: "k", UserID: "u", Name: "n"}, "invalid_request"},
	}
	for _, tc := range cases {
		result := ImportMarketDocumentToKB(context.Background(), tc.req, store, "1")
		if result.OK {
			t.Fatalf("%s 不该成功", tc.name)
		}
		if result.Error != tc.want {
			t.Fatalf("%s 错误码不对：%s", tc.name, result.Error)
		}
	}
}

func TestImportMarketDocumentRequiresStore(t *testing.T) {
	result := ImportMarketDocumentToKB(context.Background(), MarketKBImportRequest{
		KBID: "k", UserID: "u", Name: "n.md", URL: "https://example.com/x",
	}, nil, "1")
	if result.OK || result.Error != "kb_upload_failed" {
		t.Fatalf("没有 blob 存储必须明确失败：%+v", result)
	}
	if !strings.Contains(result.Detail, "blob store") {
		t.Fatalf("detail 应当说明原因：%s", result.Detail)
	}
}

func TestImportMarketDocumentFetchFailurePropagates(t *testing.T) {
	store := newTestBlobStore(t)
	// http（非 https，也不在放行名单）→ insecure_scheme
	result := ImportMarketDocumentToKB(context.Background(), MarketKBImportRequest{
		KBID: "k", UserID: "u", Name: "n.md", URL: "http://example.com/x",
	}, store, "1")
	if result.OK {
		t.Fatal("http 源应当失败")
	}
	if result.Error != "insecure_scheme" {
		t.Fatalf("错误码应当从抓取层透出：%s", result.Error)
	}
}

func TestImportMarketDocumentPayloadTooLarge(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("z", 4096)))
	}))
	defer server.Close()
	t.Setenv(tools.AllowPrivateHostsEnv, "127.0.0.1")

	// 直接调抓取层验证上限（导入层用的是 64 MiB，这里用 100 字节验证同一条路径）。
	fetch := FetchMarketDocument(context.Background(), server.URL, 100)
	if fetch.OK || fetch.Error != "payload_too_large" {
		t.Fatalf("超限应当被拒：%+v", fetch)
	}
}

func TestDecodeBase64OrNil(t *testing.T) {
	if got := decodeBase64OrNil("aGVsbG8="); string(got) != "hello" {
		t.Fatalf("解码不对：%q", string(got))
	}
	if got := decodeBase64OrNil("!!!not-base64!!!"); got != nil {
		t.Fatalf("非法 base64 应当返回 nil：%v", got)
	}
}
