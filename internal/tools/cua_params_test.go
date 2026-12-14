package tools

import "testing"

func TestAlignComputerParams(t *testing.T) {
	t.Run("schema 未知时原样透传", func(t *testing.T) {
		params := map[string]any{"window": "记事本", "app": "notepad.exe"}
		out, dropped := alignComputerParams(nil, params)
		if len(dropped) != 0 {
			t.Fatalf("schema 未知不应丢参数：%v", dropped)
		}
		if len(out) != 2 || out["window"] != "记事本" || out["app"] != "notepad.exe" {
			t.Fatalf("应原样返回：%v", out)
		}
	})

	t.Run("驱动声明了就原样传", func(t *testing.T) {
		accepted := map[string]bool{"window": true, "app": true}
		out, dropped := alignComputerParams(accepted, map[string]any{"window": "a", "app": "b"})
		if len(dropped) != 0 || out["window"] != "a" || out["app"] != "b" {
			t.Fatalf("out=%v dropped=%v", out, dropped)
		}
	})

	t.Run("名字不同但存在别名时改名", func(t *testing.T) {
		accepted := map[string]bool{"window_id": true, "app_name": true}
		out, dropped := alignComputerParams(accepted, map[string]any{"window": "0x1f", "app": "code.exe"})
		if len(dropped) != 0 {
			t.Fatalf("别名应能对上：%v", dropped)
		}
		if out["window_id"] != "0x1f" || out["app_name"] != "code.exe" {
			t.Fatalf("应按驱动名字发送：%v", out)
		}
	})

	t.Run("驱动不认识的参数被丢弃并记录", func(t *testing.T) {
		accepted := map[string]bool{"x": true, "y": true}
		out, dropped := alignComputerParams(accepted, map[string]any{"x": 1, "y": 2, "window": "w"})
		if len(out) != 2 {
			t.Fatalf("应保留驱动认识的参数：%v", out)
		}
		if len(dropped) != 1 || dropped[0] != "window" {
			t.Fatalf("应丢弃 window：%v", dropped)
		}
	})

	t.Run("参数全部对不上时调用方据此拒绝", func(t *testing.T) {
		accepted := map[string]bool{"x": true}
		out, dropped := alignComputerParams(accepted, map[string]any{"window": "w"})
		if len(out) != 0 || len(dropped) != 1 {
			t.Fatalf("out=%v dropped=%v", out, dropped)
		}
	})
}

func TestSchemaPropertyNames(t *testing.T) {
	names := schemaPropertyNames([]byte(`{"type":"object","properties":{"window_id":{"type":"string"},"app_name":{"type":"string"}}}`))
	if !names["window_id"] || !names["app_name"] || len(names) != 2 {
		t.Fatalf("解析结果不对：%v", names)
	}
	if got := schemaPropertyNames([]byte(`not json`)); got != nil {
		t.Fatalf("非法 schema 应返回 nil：%v", got)
	}
	if got := schemaPropertyNames(nil); got != nil {
		t.Fatalf("空 schema 应返回 nil：%v", got)
	}
}

func TestComputerEffectUnverifiable(t *testing.T) {
	cases := []struct {
		name        string
		structured  string
		wantRoute   string
		wantInvalid bool
	}{
		{"合成事件", `{"route":"synthetic_events","effect":"unverifiable"}`, "synthetic_events", true},
		{"仅 effect 不可验证", `{"effect":"unverifiable"}`, "", true},
		{"合成前缀的 route", `{"route":"synthetic_fallback"}`, "synthetic_fallback", true},
		{"真实注入", `{"route":"send_input","effect":"observed"}`, "send_input", false},
		{"没有标记", `{"ok":true}`, "", false},
		{"空结构化内容", ``, "", false},
		{"非 JSON", `plain text`, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route, unverifiable := computerEffectUnverifiable([]byte(tc.structured))
			if unverifiable != tc.wantInvalid || route != tc.wantRoute {
				t.Fatalf("route=%q unverifiable=%v，期望 %q/%v", route, unverifiable, tc.wantRoute, tc.wantInvalid)
			}
		})
	}
}
