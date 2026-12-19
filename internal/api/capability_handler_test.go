package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/shell/capabilities"
)

// 能力清单接口必须真的把清单报出来（设置页/引导页都靠它）。
func TestCapabilityListReportsManifest(t *testing.T) {
	SetCapabilityService(capabilities.NewService(t.TempDir(), ""))
	defer SetCapabilityService(nil)

	recorder := httptest.NewRecorder()
	NewCapabilityHandler().List(recorder, httptest.NewRequest(http.MethodGet, "/v1/system/capabilities", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("状态 = %d，期望 200：%s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Data struct {
			OK           bool `json:"ok"`
			Capabilities []struct {
				Name string `json:"name"`
			} `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是 JSON：%v（%s）", err, recorder.Body.String())
	}
	if !payload.Data.OK {
		t.Fatalf("ok 应为 true：%s", recorder.Body.String())
	}
	if len(payload.Data.Capabilities) < 4 {
		t.Fatalf("能力数量 = %d，期望至少 4", len(payload.Data.Capabilities))
	}
	names := make(map[string]bool, len(payload.Data.Capabilities))
	for _, capability := range payload.Data.Capabilities {
		names[capability.Name] = true
	}
	for _, want := range []string{"ripgrep", "chromium", "pageindex-service", "cua-driver"} {
		if !names[want] {
			t.Fatalf("缺少 %s：%v", want, names)
		}
	}
}

// 未注入安装器时必须给出可读原因（503），而不是 500 或 panic。
func TestCapabilityHandlerWithoutServiceIsServiceUnavailable(t *testing.T) {
	SetCapabilityService(nil)

	recorder := httptest.NewRecorder()
	NewCapabilityHandler().List(recorder, httptest.NewRequest(http.MethodGet, "/v1/system/capabilities", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态 = %d，期望 503：%s", recorder.Code, recorder.Body.String())
	}
}

// 安装请求是异步的：接口立刻返回，进度单独可查。
func TestCapabilityInstallIsAsyncAndProgressReadable(t *testing.T) {
	SetCapabilityService(capabilities.NewService(t.TempDir(), ""))
	defer SetCapabilityService(nil)

	handler := NewCapabilityHandler()

	installRecorder := httptest.NewRecorder()
	installRequest := httptest.NewRequest(http.MethodPost, "/v1/system/capabilities/chromium/install", nil)
	installRequest.SetPathValue("name", "chromium")
	handler.Install(installRecorder, installRequest)
	if installRecorder.Code != http.StatusOK {
		t.Fatalf("安装请求状态 = %d：%s", installRecorder.Code, installRecorder.Body.String())
	}

	progressRecorder := httptest.NewRecorder()
	progressRequest := httptest.NewRequest(http.MethodGet, "/v1/system/capabilities/chromium/progress", nil)
	progressRequest.SetPathValue("name", "chromium")
	handler.Progress(progressRecorder, progressRequest)
	if progressRecorder.Code != http.StatusOK {
		t.Fatalf("进度查询状态 = %d：%s", progressRecorder.Code, progressRecorder.Body.String())
	}
	var payload struct {
		Data struct {
			Progress struct {
				Name  string `json:"name"`
				Phase string `json:"phase"`
			} `json:"progress"`
		} `json:"data"`
	}
	if err := json.Unmarshal(progressRecorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("进度响应不是 JSON：%v", err)
	}
	if payload.Data.Progress.Name != "chromium" {
		t.Fatalf("进度里的能力名 = %q", payload.Data.Progress.Name)
	}
}
