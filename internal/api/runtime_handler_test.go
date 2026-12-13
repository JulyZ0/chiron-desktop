package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/runtime"
)

func TestWriteRuntimeErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{runtime.ErrNotInManifest, http.StatusBadRequest, "runtime.not_in_manifest"},
		{runtime.ErrPolicyDenied, http.StatusForbidden, "runtime.policy_denied"},
		{runtime.ErrChecksumMismatch, http.StatusUnprocessableEntity, "runtime.checksum_mismatch"},
		{runtime.ErrEntryMissing, http.StatusUnprocessableEntity, "runtime.entry_missing"},
		{runtime.ErrInUse, http.StatusConflict, "runtime.in_use"},
		{runtime.ErrDiskQuotaExceeded, http.StatusInsufficientStorage, "runtime.disk_quota_exceeded"},
		{runtime.ErrInstallNotFound, http.StatusNotFound, "runtime.not_found"},
		{runtime.ErrNoStore, http.StatusServiceUnavailable, "runtime.store_unavailable"},
	}
	for _, tc := range cases {
		recorder := httptest.NewRecorder()
		writeRuntimeError(recorder, tc.err)
		if recorder.Code != tc.status {
			t.Fatalf("%v: status=%d want %d", tc.err, recorder.Code, tc.status)
		}
		var payload map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%v: %v", tc.err, err)
		}
		if payload["error"] != tc.code {
			t.Fatalf("%v: code=%v want %s", tc.err, payload["error"], tc.code)
		}
	}
}

func TestRuntimeRoutesRequireAuth(t *testing.T) {
	mux := http.NewServeMux()
	pass := func(next http.Handler) http.Handler { return next }
	NewRuntimeHandler().RegisterRoutes(mux, pass, pass)

	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/system/runtimes"},
		{http.MethodPost, "/v1/system/runtimes/install"},
		{http.MethodDelete, "/v1/system/runtimes/abc"},
		{http.MethodPost, "/v1/system/runtimes/abc/verify"},
		{http.MethodPost, "/v1/system/runtimes/abc/recheck"},
		{http.MethodPost, "/v1/system/runtimes/recheck"},
		{http.MethodGet, "/v1/system/runtimes/abc/components"},
		{http.MethodPut, "/v1/system/runtimes/bindings"},
		{http.MethodGet, "/v1/system/environments"},
		{http.MethodPost, "/v1/system/runtimes/prune"},
	}
	for _, route := range routes {
		request := httptest.NewRequest(route.method, route.path, nil)
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code == http.StatusOK || recorder.Code == http.StatusNotFound {
			t.Fatalf("%s %s: status=%d（路由未注册或未要求认证）", route.method, route.path, recorder.Code)
		}
	}
}

// 安装任务失败必须能从 jobs 端点读回原因，否则 UI 只能看到一个 broken 状态。
func TestRuntimeInstallJobExposesFailure(t *testing.T) {
	handler := NewRuntimeHandler()
	job := &runtimeInstallJob{Kind: "python", Version: "3.15.3", Status: "installing", StartedAt: time.Now()}
	handler.jobs.Store("job-1", job)
	job.mu.Lock()
	job.Status = "failed"
	job.Error = "下载运行时失败：HTTP 404"
	job.mu.Unlock()

	request := httptest.NewRequest(http.MethodGet, "/v1/system/runtime-jobs/job-1", nil)
	request.SetPathValue("id", "job-1")
	recorder := httptest.NewRecorder()
	handler.Job(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Job map[string]any `json:"job"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Job["status"] != "failed" {
		t.Fatalf("job=%+v", payload.Job)
	}
	if reason, _ := payload.Job["error"].(string); !strings.Contains(reason, "HTTP 404") {
		t.Fatalf("失败原因丢失：%q", reason)
	}
}
