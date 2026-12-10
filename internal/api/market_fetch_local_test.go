package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

func TestFetchMarketDocumentSuccess(t *testing.T) {
	body := []byte("# 市场文档\n内容")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown")
		_, _ = w.Write(body)
	}))
	defer server.Close()
	t.Setenv(tools.AllowPrivateHostsEnv, "127.0.0.1")

	result := FetchMarketDocument(context.Background(), server.URL, 0)
	if !result.OK {
		t.Fatalf("应当成功：%+v", result)
	}
	decoded, err := base64.StdEncoding.DecodeString(result.Body)
	if err != nil || string(decoded) != string(body) {
		t.Fatalf("body 不对：%v %q", err, string(decoded))
	}
	sum := sha256.Sum256(body)
	if result.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 不对：%s", result.SHA256)
	}
	if result.ContentType != "text/markdown" {
		t.Fatalf("content_type 不对：%s", result.ContentType)
	}
	if result.Bytes != len(body) {
		t.Fatalf("bytes 不对：%d", result.Bytes)
	}
}

func TestFetchMarketDocumentRejectsNonHTTPS(t *testing.T) {
	result := FetchMarketDocument(context.Background(), "http://example.com/x", 0)
	if result.OK {
		t.Fatal("http 应当被拒")
	}
	if result.Error != "insecure_scheme" {
		t.Fatalf("错误码不对：%s", result.Error)
	}
	if !strings.Contains(result.Detail, "must use https") {
		t.Fatalf("detail 不对：%s", result.Detail)
	}

	// 空 URL
	empty := FetchMarketDocument(context.Background(), "   ", 0)
	if empty.Error != "invalid_url" {
		t.Fatalf("空 URL 错误码不对：%s", empty.Error)
	}
}

func TestFetchMarketDocumentPayloadTooLarge(t *testing.T) {
	payload := strings.Repeat("x", 2048)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 不设 Content-Length，逼它走流式累计那条分支。
		w.Header().Set("Transfer-Encoding", "chunked")
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()
	t.Setenv(tools.AllowPrivateHostsEnv, "127.0.0.1")

	result := FetchMarketDocument(context.Background(), server.URL, 100)
	if result.OK {
		t.Fatal("超限应当失败")
	}
	if result.Error != "payload_too_large" {
		t.Fatalf("错误码不对：%s (%s)", result.Error, result.Detail)
	}
	if result.MaxBytes != 100 {
		t.Fatalf("max_bytes 应当回显：%d", result.MaxBytes)
	}
}

func TestFetchMarketDocumentDeclaredLengthTooLarge(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("y", 4096)))
	}))
	defer server.Close()
	t.Setenv(tools.AllowPrivateHostsEnv, "127.0.0.1")

	result := FetchMarketDocument(context.Background(), server.URL, 1024)
	if result.Error != "payload_too_large" {
		t.Fatalf("声明长度超限应当被拒：%+v", result)
	}
	if !strings.Contains(result.Detail, "declared size") {
		t.Fatalf("detail 应当说明声明长度：%s", result.Detail)
	}
}

func TestFetchMarketDocumentFollowsRedirects(t *testing.T) {
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("final"))
	}))
	defer final.Close()

	hop2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, final.URL, http.StatusFound)
	}))
	defer hop2.Close()

	hop1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, hop2.URL, http.StatusTemporaryRedirect)
	}))
	defer hop1.Close()

	t.Setenv(tools.AllowPrivateHostsEnv, "127.0.0.1")
	result := FetchMarketDocument(context.Background(), hop1.URL, 0)
	if !result.OK {
		t.Fatalf("两跳重定向应当成功：%+v", result)
	}
	decoded, _ := base64.StdEncoding.DecodeString(result.Body)
	if string(decoded) != "final" {
		t.Fatalf("应当取到最终内容：%q", string(decoded))
	}
}

func TestFetchMarketDocumentTooManyRedirects(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, server.URL+"/again", http.StatusFound)
	}))
	defer server.Close()
	t.Setenv(tools.AllowPrivateHostsEnv, "127.0.0.1")

	result := FetchMarketDocument(context.Background(), server.URL, 0)
	if result.Error != "too_many_redirects" {
		t.Fatalf("应当报重定向过多：%+v", result)
	}
}

func TestFetchMarketDocumentBadStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	t.Setenv(tools.AllowPrivateHostsEnv, "127.0.0.1")

	result := FetchMarketDocument(context.Background(), server.URL, 0)
	if result.Error != "bad_status" {
		t.Fatalf("404 应当 bad_status：%+v", result)
	}
}

func TestClassifyMarketURLProblem(t *testing.T) {
	cases := map[string]string{
		"blocked scheme: ftp":                           "insecure_scheme",
		"cannot resolve host":                           "source_unreachable",
		"blocked address (internal/private): 127.0.0.1": "blocked_url",
		"invalid url: x":                                "invalid_url",
	}
	for reason, want := range cases {
		if got := classifyMarketURLProblem(reason); got != want {
			t.Fatalf("%q → %q，期望 %q", reason, got, want)
		}
	}
}

func TestParsePositiveInt(t *testing.T) {
	if value, err := parsePositiveInt("4096"); err != nil || value != 4096 {
		t.Fatalf("解析失败：%d %v", value, err)
	}
	for _, bad := range []string{"", "-1", "1.5", "abc", "1 2"} {
		if _, err := parsePositiveInt(bad); err == nil {
			t.Fatalf("%q 应当报错", bad)
		}
	}
}
