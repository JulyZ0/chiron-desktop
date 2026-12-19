package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/config"
)

const testShareToken = "15aumplina0buvsa"

// 用户报告的原样复现：桌面版走进程内桥，r.Host 被填成 "local"，
// 旧实现直接拼成 http://local/s/<token>，谁都打不开。
func TestShareLinkNeverFabricatesBridgeAuthority(t *testing.T) {
	req := httptest.NewRequest("POST", "http://local/v1/conversations/abc/share", nil)
	req.Host = "local"

	link := shareLinkFor(&config.Config{Port: "52341"}, req, testShareToken)
	if strings.Contains(link.URL, "://local/") || link.URL == "http://local"+sharePathPrefix+testShareToken {
		t.Fatalf("拼出了进程内桥的假地址：%q", link.URL)
	}
	if link.URL != "http://127.0.0.1:52341"+sharePathPrefix+testShareToken {
		t.Fatalf("应回落到本机真实端口，得到 %q", link.URL)
	}
	if !link.LocalOnly {
		t.Fatal("回环地址必须标成本机可访问")
	}
	if link.Source != shareSourceLoopback {
		t.Fatalf("来源应为 %q，得到 %q", shareSourceLoopback, link.Source)
	}
	if link.Note != shareLinkNotePublicBaseMissing {
		t.Fatalf("没配对外地址时要带 %q，得到 %q", shareLinkNotePublicBaseMissing, link.Note)
	}
}

func TestShareLinkPrefersConfiguredPublicBase(t *testing.T) {
	cases := []struct {
		name      string
		publicURL string
		want      string
		localOnly bool
	}{
		{name: "域名", publicURL: "https://chat.example.com", want: "https://chat.example.com" + sharePathPrefix + testShareToken},
		{name: "去掉尾斜杠", publicURL: "https://chat.example.com/", want: "https://chat.example.com" + sharePathPrefix + testShareToken},
		{name: "带子路径", publicURL: "https://example.com/chiron/", want: "https://example.com/chiron" + sharePathPrefix + testShareToken},
		{name: "本机地址标 local", publicURL: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080" + sharePathPrefix + testShareToken, localOnly: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "http://192.168.1.9:8080/v1/conversations/abc/share", nil)
			req.Host = "192.168.1.9:8080"
			link := shareLinkFor(&config.Config{PublicBaseURL: tc.publicURL, Port: "8080"}, req, testShareToken)
			if link.URL != tc.want {
				t.Fatalf("URL = %q，应为 %q", link.URL, tc.want)
			}
			if link.LocalOnly != tc.localOnly {
				t.Fatalf("LocalOnly = %v，应为 %v", link.LocalOnly, tc.localOnly)
			}
			if link.Source != shareSourcePublicBase {
				t.Fatalf("来源应为 %q，得到 %q", shareSourcePublicBase, link.Source)
			}
			if link.Note != "" {
				t.Fatalf("配了对外地址不该带 note，得到 %q", link.Note)
			}
		})
	}
}

// 没配对外地址时用「本次请求的真实 scheme+host」。
func TestShareLinkFallsBackToRequestHost(t *testing.T) {
	cases := []struct {
		name      string
		target    string
		host      string
		remote    string
		header    map[string]string
		want      string
		localOnly bool
	}{
		{
			name:   "局域网 IP",
			target: "http://192.168.1.9:8080/v1/conversations/abc/share",
			host:   "192.168.1.9:8080",
			remote: "192.168.1.20:5555",
			want:   "http://192.168.1.9:8080" + sharePathPrefix + testShareToken,
		},
		{
			name:   "公网域名",
			target: "https://chat.example.com/v1/conversations/abc/share",
			host:   "chat.example.com",
			remote: "203.0.113.7:5555",
			want:   "https://chat.example.com" + sharePathPrefix + testShareToken,
		},
		{
			name:      "请求落在回环上",
			target:    "http://127.0.0.1:8080/v1/conversations/abc/share",
			host:      "127.0.0.1:8080",
			remote:    "127.0.0.1:5555",
			want:      "http://127.0.0.1:8080" + sharePathPrefix + testShareToken,
			localOnly: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{Port: "8080", TrustedProxyCIDRs: []string{"10.0.0.0/8"}}
			req := httptest.NewRequest("POST", tc.target, nil)
			req.Host = tc.host
			req.RemoteAddr = tc.remote
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			link := shareLinkFor(cfg, req, testShareToken)
			if link.URL != tc.want {
				t.Fatalf("URL = %q，应为 %q", link.URL, tc.want)
			}
			if link.LocalOnly != tc.localOnly {
				t.Fatalf("LocalOnly = %v，应为 %v", link.LocalOnly, tc.localOnly)
			}
			if link.Source != shareSourceRequest {
				t.Fatalf("来源应为 %q，得到 %q", shareSourceRequest, link.Source)
			}
		})
	}
}

// 可信代理的 X-Forwarded-* 仍然生效（反代部署下的分享链接要对）。
func TestShareLinkHonoursForwardedHeadersFromTrustedProxy(t *testing.T) {
	cfg := &config.Config{Port: "8080", TrustedProxyCIDRs: []string{"10.0.0.0/8"}}
	req := httptest.NewRequest("POST", "http://10.1.2.3:8080/v1/conversations/abc/share", nil)
	req.Host = "10.1.2.3:8080"
	req.RemoteAddr = "10.9.9.9:443"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "chat.example.com")

	link := shareLinkFor(cfg, req, testShareToken)
	if want := "https://chat.example.com" + sharePathPrefix + testShareToken; link.URL != want {
		t.Fatalf("URL = %q，应为 %q", link.URL, want)
	}
}

// 什么都没配、连请求也来自进程内桥：必须留空 + 带 note，不能给个看起来能用的链接。
func TestShareLinkEmptyWhenNothingUsable(t *testing.T) {
	req := httptest.NewRequest("POST", "http://local/v1/conversations/abc/share", nil)
	req.Host = "local"

	for _, cfg := range []*config.Config{nil, {}, {Port: "not-a-port"}, {Port: ""}} {
		link := shareLinkFor(cfg, req, testShareToken)
		if link.URL != "" {
			t.Fatalf("cfg=%+v 时不该产出地址，得到 %q", cfg, link.URL)
		}
		if link.Note != shareLinkNotePublicBaseMissing {
			t.Fatalf("cfg=%+v 的 note = %q", cfg, link.Note)
		}
	}

	if got := shareLinkFor(&config.Config{Port: "8080"}, req, "   "); got.URL != "" {
		t.Fatalf("空 token 不该产出地址，得到 %q", got.URL)
	}
}

// 后台把对外地址误存成 http://local 这类伪主机时，不能把它原样拼进链接。
func TestShareLinkSkipsUnusableConfiguredBase(t *testing.T) {
	req := httptest.NewRequest("POST", "http://192.168.1.9:8080/v1/conversations/abc/share", nil)
	req.Host = "192.168.1.9:8080"
	req.RemoteAddr = "192.168.1.20:5555"

	cfg := &config.Config{PublicBaseURL: "http://local", Port: "8080"}
	link := shareLinkFor(cfg, req, testShareToken)
	if link.Source != shareSourceRequest {
		t.Fatalf("应跳过不可用的对外地址，来源 = %q", link.Source)
	}
	if want := "http://192.168.1.9:8080" + sharePathPrefix + testShareToken; link.URL != want {
		t.Fatalf("URL = %q，应为 %q", link.URL, want)
	}
}

// 响应字段是四条端点共用的：url 为空时前端只能靠 url_note 说清原因。
func TestShareInfoPayloadDescribesLinkScope(t *testing.T) {
	req := httptest.NewRequest("POST", "http://local/v1/conversations/abc/share", nil)
	req.Host = "local"

	handler := &ShareHandler{cfg: &config.Config{Port: "52341"}}
	payload := handler.shareInfoPayload(req, &activeShareInfo{ID: testShareToken})

	if payload["url"] != "http://127.0.0.1:52341"+sharePathPrefix+testShareToken {
		t.Fatalf("url = %v", payload["url"])
	}
	if payload["url_local_only"] != true {
		t.Fatalf("url_local_only = %v，应为 true", payload["url_local_only"])
	}
	if payload["url_source"] != shareSourceLoopback {
		t.Fatalf("url_source = %v", payload["url_source"])
	}
	if payload["url_note"] != shareLinkNotePublicBaseMissing {
		t.Fatalf("url_note = %v，应为 %q", payload["url_note"], shareLinkNotePublicBaseMissing)
	}

	handler.cfg = &config.Config{PublicBaseURL: "https://chat.example.com"}
	payload = handler.shareInfoPayload(req, &activeShareInfo{ID: testShareToken})
	if payload["url"] != "https://chat.example.com"+sharePathPrefix+testShareToken {
		t.Fatalf("配了对外地址后 url = %v", payload["url"])
	}
	if payload["url_local_only"] != false {
		t.Fatalf("对外地址不该标成本机可访问：%v", payload["url_local_only"])
	}
	if _, ok := payload["url_note"]; ok {
		t.Fatalf("配了对外地址不该带 url_note：%v", payload["url_note"])
	}
}
