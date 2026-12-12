package api

import "testing"

func TestParseSearchSettingsRows(t *testing.T) {
	cfg := parseSearchSettingsRows([]map[string]any{
		{"key": "searxng_base_url", "raw": "http://127.0.0.1:8080/"},
		{"key": "searxng_language", "raw": "zh-CN"},
		{"key": "searxng_timeout_seconds", "raw": "12"},
		{"key": "searxng_allow_private", "raw": "true"},
	})
	if cfg.BaseURL != "http://127.0.0.1:8080/" || cfg.Language != "zh-CN" {
		t.Fatalf("基础字段解析不对：%+v", cfg)
	}
	if cfg.TimeoutSeconds != 12 || !cfg.AllowPrivate {
		t.Fatalf("数值/布尔解析不对：%+v", cfg)
	}
	if cfg.provider() != "searxng" {
		t.Fatalf("配置了 base_url 应走 searxng：%s", cfg.provider())
	}

	defaults := parseSearchSettingsRows(nil)
	if defaults.Language != "auto" || defaults.TimeoutSeconds != 10 || defaults.AllowPrivate {
		t.Fatalf("默认值不对：%+v", defaults)
	}
	if defaults.provider() != "duckduckgo" {
		t.Fatalf("未配置时应回退 DDG：%s", defaults.provider())
	}
}

func TestValidateSearchSettings(t *testing.T) {
	cases := []struct {
		name    string
		cfg     searchSettings
		wantErr bool
	}{
		{"默认配置可用", defaultSearchSettings(), false},
		{"公网 https", searchSettings{BaseURL: "https://search.example.com", Language: "auto", TimeoutSeconds: 10}, false},
		{"内网实例", searchSettings{BaseURL: "http://127.0.0.1:8080", Language: "zh-CN", TimeoutSeconds: 10, AllowPrivate: true}, false},
		{"非 http 协议", searchSettings{BaseURL: "ftp://example.com", Language: "auto", TimeoutSeconds: 10}, true},
		{"超时越界", searchSettings{BaseURL: "", Language: "auto", TimeoutSeconds: 120}, true},
		{"语言含空格", searchSettings{BaseURL: "", Language: "zh CN", TimeoutSeconds: 10}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSearchSettings(tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v，期望 wantErr=%v", err, tc.wantErr)
			}
		})
	}
}
