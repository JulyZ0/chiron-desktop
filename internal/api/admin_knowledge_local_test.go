package api

// admin_knowledge_local_test.go：本地知识库服务接口的契约测试。
//
// 只盯 HTTP 层：状态码必须是 200、失败必须是 ok:false + reason（不是 500），
// 以及 stop 的幂等。子进程生命周期本身在 internal/knowledge 的
// localservice_test.go 里用假 python 全覆盖（那里才能安全地起进程）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
)

// decodeLocalKnowledge 解出 {success, data} 里的 data。
func decodeLocalKnowledge(t *testing.T, recorder *httptest.ResponseRecorder) (bool, map[string]any) {
	t.Helper()
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码应当是 200（失败也要能读原因），得到 %d：%s", recorder.Code, recorder.Body.String())
	}
	var envelope struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("响应不是合法 JSON：%v（%s）", err, recorder.Body.String())
	}
	if !envelope.Success {
		t.Fatalf("外层 success 应当为 true：%s", recorder.Body.String())
	}
	return envelope.Data["ok"] == true, envelope.Data
}

// newLocalKnowledgeHandler 造一个注入了管理器的 AdminHandler（不碰数据库）。
func newLocalKnowledgeHandler(t *testing.T, opts knowledge.LocalServiceOptions) *AdminHandler {
	t.Helper()
	if opts.ReadyTimeout == 0 {
		opts.ReadyTimeout = 5 * time.Second
	}
	handler := &AdminHandler{}
	handler.localKnowledge = knowledge.NewLocalService(opts)
	t.Cleanup(handler.localKnowledge.Shutdown)
	return handler
}

// TestLocalKnowledgeStatusEndpoint 验证没启动时的状态是 stopped。
func TestLocalKnowledgeStatusEndpoint(t *testing.T) {
	handler := newLocalKnowledgeHandler(t, knowledge.LocalServiceOptions{})
	recorder := httptest.NewRecorder()
	handler.GetLocalKnowledgeStatus(recorder, httptest.NewRequest(http.MethodGet, "/v1/admin/knowledge/local/status", nil))

	ok, data := decodeLocalKnowledge(t, recorder)
	if !ok {
		t.Fatalf("未启动时 status 的 ok 应当为 true：%+v", data)
	}
	if data["state"] != knowledge.LocalServiceStopped {
		t.Fatalf("未启动时 state 应当是 stopped：%+v", data)
	}
	if data["running"] != false || data["base_url"] != "" {
		t.Fatalf("未启动时不该有运行态：%+v", data)
	}
}

// TestLocalKnowledgeStartMissingInterpreterIsReadable 是本接口最重要的一条：
// 缺 Python 时必须回 200 + ok:false + 具体原因，而不是 500 或空成功。
func TestLocalKnowledgeStartMissingInterpreterIsReadable(t *testing.T) {
	service := t.TempDir()
	if err := os.MkdirAll(filepath.Join(service, "app"), 0o755); err != nil {
		t.Fatalf("建 app 目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(service, "app", "search_api.py"), []byte(""), 0o644); err != nil {
		t.Fatalf("写 search_api.py 失败：%v", err)
	}
	missing := filepath.Join(t.TempDir(), "no-such-python.exe")
	handler := newLocalKnowledgeHandler(t, knowledge.LocalServiceOptions{
		ServiceDir: service,
		PythonPath: missing,
	})

	recorder := httptest.NewRecorder()
	handler.StartLocalKnowledge(recorder, httptest.NewRequest(http.MethodPost, "/v1/admin/knowledge/local/start", nil))

	ok, data := decodeLocalKnowledge(t, recorder)
	if ok {
		t.Fatalf("缺解释器时 ok 必须为 false：%+v", data)
	}
	if data["state"] != knowledge.LocalServiceNotInstalled {
		t.Fatalf("缺解释器时 state 应当是 not_installed：%+v", data)
	}
	reason, _ := data["reason"].(string)
	for _, want := range []string{"Python 解释器", missing} {
		if !strings.Contains(reason, want) {
			t.Fatalf("reason 里应当包含 %q：%q", want, reason)
		}
	}
}

// TestLocalKnowledgeStopIsIdempotent 验证 stop 幂等且不报错。
func TestLocalKnowledgeStopIsIdempotent(t *testing.T) {
	handler := newLocalKnowledgeHandler(t, knowledge.LocalServiceOptions{})
	for attempt := 0; attempt < 2; attempt++ {
		recorder := httptest.NewRecorder()
		handler.StopLocalKnowledge(recorder, httptest.NewRequest(http.MethodPost, "/v1/admin/knowledge/local/stop", nil))
		ok, data := decodeLocalKnowledge(t, recorder)
		if !ok {
			t.Fatalf("第 %d 次 stop 的 ok 应当为 true：%+v", attempt+1, data)
		}
		if data["state"] != knowledge.LocalServiceStopped {
			t.Fatalf("第 %d 次 stop 之后应当是 stopped：%+v", attempt+1, data)
		}
	}
}

// TestLocalKnowledgeManagerIsSingleton 确认同一 handler 复用同一个管理器：
// 每次请求 new 一个就没人知道上一个子进程的 pid，收尸必然失效。
func TestLocalKnowledgeManagerIsSingleton(t *testing.T) {
	handler := &AdminHandler{}
	first := handler.localKnowledgeService()
	second := handler.localKnowledgeService()
	if first != second {
		t.Fatal("localKnowledgeService 必须是单例")
	}
	if handler.localKnowledgeIfAny() != first {
		t.Fatal("localKnowledgeIfAny 应当返回同一个实例")
	}
}
