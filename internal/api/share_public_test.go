package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/jackc/pgx/v5"
)

// 公开分享读接口的形状：/v1/share/{id} 是公开路由（routes_public.go 只挂了限流），
// 所以这里一律用「没带 Authorization / Cookie 的请求」跑，验证匿名可读，
// 并验证过期 / 撤销 / 不存在都给出明确的 code，而不是空白页。

type shareResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
	Code    string `json:"code"`
	Data    struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	} `json:"data"`
}

type fakeShareStore struct {
	share []any // conversation_shares 那一行
	err   error // QueryRow 的错误（pgx.ErrNoRows 表示不存在）
	rows  [][]any
}

func (f *fakeShareStore) QueryRow(_ context.Context, _ string, _ ...interface{}) pgx.Row {
	return fakeShareRow{values: f.share, err: f.err}
}

func (f *fakeShareStore) Query(_ context.Context, _ string, _ ...interface{}) (pgx.Rows, error) {
	return &fakeShareRows{rows: f.rows}, nil
}

type fakeShareRow struct {
	values []any
	err    error
}

func (r fakeShareRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return fmt.Errorf("fakeShareRow: 列数不匹配 want %d got %d", len(r.values), len(dest))
	}
	for i := range dest {
		if err := assignFakeValue(dest[i], r.values[i]); err != nil {
			return err
		}
	}
	return nil
}

// fakeShareRows 只实现 handler 真正用到的方法；其余方法由内嵌接口兜底。
type fakeShareRows struct {
	pgx.Rows
	rows [][]any
	i    int
}

func (r *fakeShareRows) Close() {}

func (r *fakeShareRows) Err() error { return nil }

func (r *fakeShareRows) Next() bool {
	if r.i >= len(r.rows) {
		return false
	}
	r.i++
	return true
}

func (r *fakeShareRows) Scan(dest ...any) error {
	if r.i == 0 || r.i > len(r.rows) {
		return errors.New("fakeShareRows: Scan 越界")
	}
	row := r.rows[r.i-1]
	if len(dest) != len(row) {
		return fmt.Errorf("fakeShareRows: 列数不匹配 want %d got %d", len(row), len(dest))
	}
	for i := range dest {
		if err := assignFakeValue(dest[i], row[i]); err != nil {
			return err
		}
	}
	return nil
}

func assignFakeValue(dest, src any) error {
	switch d := dest.(type) {
	case *string:
		v, ok := src.(string)
		if !ok {
			return fmt.Errorf("fakeShareRow: 不能把 %T 读成 string", src)
		}
		*d = v
	case *time.Time:
		v, ok := src.(time.Time)
		if !ok {
			return fmt.Errorf("fakeShareRow: 不能把 %T 读成 time.Time", src)
		}
		*d = v
	case *[]string:
		v, ok := src.([]string)
		if !ok {
			return fmt.Errorf("fakeShareRow: 不能把 %T 读成 []string", src)
		}
		*d = v
	case **time.Time:
		v, ok := src.(*time.Time)
		if !ok {
			return fmt.Errorf("fakeShareRow: 不能把 %T 读成 *time.Time", src)
		}
		*d = v
	case **int:
		v, ok := src.(*int)
		if !ok {
			return fmt.Errorf("fakeShareRow: 不能把 %T 读成 *int", src)
		}
		*d = v
	case *int64:
		v, ok := src.(int64)
		if !ok {
			return fmt.Errorf("fakeShareRow: 不能把 %T 读成 int64", src)
		}
		*d = v
	default:
		return fmt.Errorf("fakeShareRow: 未支持的 Scan 目标 %T", dest)
	}
	return nil
}

// fakeShareRowValues 按 PublicGet 那条 SELECT 的列序造一行。
func fakeShareRowValues(expiresAt, revokedAt *time.Time, passwordHash string, maxViews *int, views int64) []any {
	return []any{
		testShareToken,
		"session-1",
		"分享标题",
		[]string{"m1", "m2"},
		time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
		revokedAt,
		expiresAt,
		passwordHash,
		maxViews,
		views,
	}
}

func newPublicShareTestHandler(store *fakeShareStore) (*ShareHandler, *int32) {
	var recorded int32
	return &ShareHandler{
		cfg:   &config.Config{},
		store: store,
		access: func(context.Context, shareAccessEntry) {
			atomic.AddInt32(&recorded, 1)
		},
	}, &recorded
}

func futureTime() *time.Time {
	v := time.Now().Add(48 * time.Hour)
	return &v
}

func pastTime() *time.Time {
	v := time.Now().Add(-48 * time.Hour)
	return &v
}

func decodeShareResponse(t *testing.T, body []byte) shareResponse {
	t.Helper()
	var resp shareResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("解析响应失败：%v（body=%s）", err, string(body))
	}
	return resp
}

func servePublicShare(handler *ShareHandler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/share/"+testShareToken, nil)
	req.SetPathValue("id", testShareToken)
	rec := httptest.NewRecorder()
	handler.PublicGet(rec, req)
	return rec
}

// 公开路由：不登录、不带任何凭据也能拿到消息体。
func TestPublicShareGetIsAnonymous(t *testing.T) {
	store := &fakeShareStore{
		share: fakeShareRowValues(futureTime(), nil, "", nil, 0),
		rows: [][]any{
			{"user", "<user_input>\n今天写点什么\n</user_input>", time.Date(2026, 12, 13, 12, 1, 0, 0, time.UTC)},
			{"assistant", "写点代码。", time.Date(2026, 12, 13, 12, 2, 0, 0, time.UTC)},
		},
	}
	handler, recorded := newPublicShareTestHandler(store)
	rec := servePublicShare(handler)

	if rec.Code != http.StatusOK {
		t.Fatalf("匿名读取应 200，得到 %d：%s", rec.Code, rec.Body.String())
	}
	resp := decodeShareResponse(t, rec.Body.Bytes())
	if !resp.Success || resp.Data.ID != testShareToken {
		t.Fatalf("响应不对：%s", rec.Body.String())
	}
	if resp.Data.Title != "分享标题" {
		t.Fatalf("title = %q", resp.Data.Title)
	}
	if len(resp.Data.Messages) != 2 {
		t.Fatalf("应返回 2 条消息，得到 %d", len(resp.Data.Messages))
	}
	// <user_input> 包裹必须剥掉：分享页只展示正文。
	if resp.Data.Messages[0].Content != "今天写点什么" {
		t.Fatalf("用户消息没剥标签：%q", resp.Data.Messages[0].Content)
	}
	// 访问日志是异步写的：给它一点时间，别跟 goroutine 抢。
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(recorded) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(recorded) == 0 {
		t.Fatal("成功读取后应记录一次访问")
	}
}

func TestPublicShareGetRejectsInactiveShares(t *testing.T) {
	cases := []struct {
		name      string
		store     *fakeShareStore
		wantHTTP  int
		wantError string
		wantCode  string
	}{
		{
			name:      "不存在",
			store:     &fakeShareStore{err: pgx.ErrNoRows},
			wantHTTP:  http.StatusNotFound,
			wantError: "share not found",
			wantCode:  CodeNotFound,
		},
		{
			name:      "已撤销",
			store:     &fakeShareStore{share: fakeShareRowValues(futureTime(), pastTime(), "", nil, 0)},
			wantHTTP:  http.StatusGone,
			wantError: "share revoked",
			wantCode:  CodeShareRevoked,
		},
		{
			name:      "已过期",
			store:     &fakeShareStore{share: fakeShareRowValues(pastTime(), nil, "", nil, 0)},
			wantHTTP:  http.StatusGone,
			wantError: "share expired",
			wantCode:  CodeShareExpired,
		},
		{
			name:      "没有 expires_at 视为失效",
			store:     &fakeShareStore{share: fakeShareRowValues(nil, nil, "", nil, 0)},
			wantHTTP:  http.StatusGone,
			wantError: "share expired",
			wantCode:  CodeShareExpired,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, _ := newPublicShareTestHandler(tc.store)
			rec := servePublicShare(handler)

			if rec.Code != tc.wantHTTP {
				t.Fatalf("状态码 = %d，应为 %d：%s", rec.Code, tc.wantHTTP, rec.Body.String())
			}
			resp := decodeShareResponse(t, rec.Body.Bytes())
			if resp.Success {
				t.Fatalf("失败响应不该是 success：%s", rec.Body.String())
			}
			if resp.Error != tc.wantError {
				t.Fatalf("error = %q，应为 %q", resp.Error, tc.wantError)
			}
			if resp.Code != tc.wantCode {
				t.Fatalf("code = %q，应为 %q", resp.Code, tc.wantCode)
			}
		})
	}
}

// 超出 max_views 也要有明确 code，前端据此显示「访问次数已达上限」。
func TestPublicShareGetRejectsViewLimit(t *testing.T) {
	maxViews := 1
	store := &fakeShareStore{share: fakeShareRowValues(futureTime(), nil, "", &maxViews, 1)}
	handler, _ := newPublicShareTestHandler(store)
	rec := servePublicShare(handler)

	if rec.Code != http.StatusGone {
		t.Fatalf("状态码 = %d，应为 410：%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), CodeShareViewLimit) {
		t.Fatalf("响应里应带 %q：%s", CodeShareViewLimit, rec.Body.String())
	}
}
