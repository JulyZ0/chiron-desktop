package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/scoop"
)

// passthrough 是不做鉴权的中间件，仅用于验证路由是否注册。
func passthrough(next http.Handler) http.Handler { return next }

// 新接线的四个端点必须真的挂在 mux 上。
//
// 这里同时充当 ServeMux 冲突检查：`/scoop/search` 与 `/scoop/search/remote`、
// `/scoop/apps/{app}/update` 与 `.../hold` 一旦冲突，注册阶段就会 panic。
func TestScoopNewRoutesRegistered(t *testing.T) {
	mux := http.NewServeMux()
	NewScoopHandler().RegisterRoutes(mux, passthrough, passthrough)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/system/scoop/cleanup"},
		{http.MethodPost, "/v1/system/scoop/apps/git/hold"},
		{http.MethodGet, "/v1/system/scoop/search/remote"},
		{http.MethodGet, "/v1/system/scoop/jobs/any-id/log"},
	}
	for _, tc := range cases {
		request := httptest.NewRequest(tc.method, tc.path, nil)
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code == http.StatusNotFound {
			t.Fatalf("%s %s 未注册（404）", tc.method, tc.path)
		}
	}
}

// newLogJobHandler 造一个已结束、带日志的任务，避免依赖真实 scoop 安装。
func newLogJobHandler(t *testing.T, lines []string, closed bool) (*ScoopHandler, string) {
	t.Helper()
	jobID := "job-1"
	log := scoop.NewLogBuffer(0)
	for _, line := range lines {
		log.Append(scoop.LogStdout, line)
	}
	now := time.Now()
	status := "running"
	if closed {
		status = "succeeded"
	}
	job := &scoopJob{
		ID: jobID, Action: "install", App: "git", Status: status,
		StartedAt: now, Log: log,
	}
	if closed {
		job.FinishedAt = &now
		log.Close()
	}
	handler := &ScoopHandler{}
	handler.jobs.Store(jobID, job)
	return handler, jobID
}

// SSE 端点：先逐行 event: log，最后 event: done 带终态。
func TestScoopJobLogStreamsThenDone(t *testing.T) {
	handler, jobID := newLogJobHandler(t, []string{"resolving manifest\ndownloading", "installing"}, true)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/system/scoop/jobs/{id}/log", handler.JobLog)

	request := httptest.NewRequest(http.MethodGet, "/v1/system/scoop/jobs/"+jobID+"/log", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "text/event-stream") {
		t.Fatalf("Content-Type=%q，应为 text/event-stream", got)
	}
	body := recorder.Body.String()
	if got := strings.Count(body, "event: log"); got != 3 {
		t.Fatalf("应有 3 条日志帧（2 行 + 1 行），实际 %d：\n%s", got, body)
	}
	if !strings.Contains(body, "event: done") {
		t.Fatalf("任务结束后必须发 done 帧：\n%s", body)
	}

	// done 帧必须带终态，否则客户端还得再查一次。
	doneAt := strings.Index(body, "event: done")
	if doneAt < 0 {
		t.Fatal("缺少 done 帧")
	}
	var done map[string]any
	for _, line := range strings.Split(body[doneAt:], "\n") {
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			if err := json.Unmarshal([]byte(payload), &done); err != nil {
				t.Fatalf("done 帧 data 不是合法 JSON：%v", err)
			}
			break
		}
	}
	if done["status"] != "succeeded" {
		t.Fatalf("done 帧终态应已落定，实际 status=%v", done["status"])
	}
	if done["log_lines"] != float64(3) {
		t.Fatalf("log_lines=%v，期望 3", done["log_lines"])
	}

	// 日志帧按 seq 递增，断线续传才有意义。
	firstLog := strings.Index(body, "event: log")
	if firstLog < 0 || firstLog > doneAt {
		t.Fatal("日志帧应排在 done 之前")
	}
}

// after 参数用于断线续传：只补发该序号之后的行。
func TestScoopJobLogResumesAfterSeq(t *testing.T) {
	handler, jobID := newLogJobHandler(t, []string{"one\ntwo\nthree"}, true)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/system/scoop/jobs/{id}/log", handler.JobLog)

	request := httptest.NewRequest(http.MethodGet, "/v1/system/scoop/jobs/"+jobID+"/log?after=1", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	if got := strings.Count(recorder.Body.String(), "event: log"); got != 2 {
		t.Fatalf("after=1 应补发 2 行，实际 %d：\n%s", got, recorder.Body.String())
	}
}

// 不存在的任务必须 404，而且要给可读原因。
func TestScoopJobLogUnknownJob(t *testing.T) {
	handler := &ScoopHandler{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/system/scoop/jobs/{id}/log", handler.JobLog)

	request := httptest.NewRequest(http.MethodGet, "/v1/system/scoop/jobs/missing/log", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status=%d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "scoop.job_not_found") {
		t.Fatalf("应返回可识别的错误码：%s", recorder.Body.String())
	}
}

// 环形缓冲淘汰早期行时，流里必须出现"日志不完整"的提示。
func TestScoopJobLogReportsDroppedLines(t *testing.T) {
	jobID := "job-drop"
	log := scoop.NewLogBuffer(2) // 只保留 2 行
	log.Append(scoop.LogStdout, "a\nb\nc\nd")
	log.Close()
	now := time.Now()
	job := &scoopJob{ID: jobID, Action: "install", Status: "succeeded", StartedAt: now, FinishedAt: &now, Log: log}
	handler := &ScoopHandler{}
	handler.jobs.Store(jobID, job)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/system/scoop/jobs/{id}/log", handler.JobLog)
	request := httptest.NewRequest(http.MethodGet, "/v1/system/scoop/jobs/"+jobID+"/log", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	if !strings.Contains(recorder.Body.String(), "被淘汰") {
		t.Fatalf("必须提示日志不完整：\n%s", recorder.Body.String())
	}
}

// cleanup 的 dry-run 在 scoop 不可用时要给出 503 + 原因，而不是 500。
func TestScoopCleanupWithoutServiceIsUnavailable(t *testing.T) {
	handler := &ScoopHandler{service: nil}
	if handler.svc() != nil {
		t.Skip("本环境有共享 scoop 服务，跳过不可用路径")
	}
	recorder := httptest.NewRecorder()
	handler.Cleanup(recorder, httptest.NewRequest(http.MethodPost, "/v1/system/scoop/cleanup", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

// 并发起两个任务不会互相覆盖日志（job 各自持有缓冲）。
func TestScoopJobLogIsPerJob(t *testing.T) {
	handler := &ScoopHandler{}
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			log := scoop.NewLogBuffer(0)
			log.Append(scoop.LogStdout, "from-"+id)
			log.Close()
			handler.jobs.Store(id, &scoopJob{ID: id, Status: "succeeded", StartedAt: time.Now(), Log: log})
		}(id)
	}
	wg.Wait()

	for _, id := range []string{"a", "b"} {
		value, ok := handler.jobs.Load(id)
		if !ok {
			t.Fatalf("任务 %s 丢失", id)
		}
		job := value.(*scoopJob)
		page := job.Log.Snapshot(0)
		if len(page.Lines) != 1 || page.Lines[0].Text != "from-"+id {
			t.Fatalf("任务 %s 的日志串了：%+v", id, page.Lines)
		}
	}
}
