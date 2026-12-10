package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestSerializeKnowledgeBaseFull(t *testing.T) {
	row := map[string]any{
		"id":               "kb-1",
		"name":             "产品文档",
		"description":      "描述",
		"provider":         "openai",
		"visibility":       "tenant",
		"status":           "ready",
		"enabled":          false,
		"document_count":   int64(7),
		"total_size_bytes": int64(2048),
		"credits_consumed": int64(13),
		"error_message":    "",
		"config":           `{"index_model":"text-embedding-3-small","chat_model":"gpt-4o"}`,
		"created_at":       time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		"updated_at":       nil,
	}
	item := SerializeKnowledgeBase(row)

	// **15 个键一个都不能少**：前端按这些键渲染。
	for _, key := range []string{
		"id", "name", "description", "provider", "visibility", "status", "enabled",
		"document_count", "total_size_bytes", "credits_consumed", "error_message",
		"index_model", "chat_model", "config", "created_at", "updated_at",
	} {
		if _, ok := item[key]; !ok {
			t.Fatalf("缺字段 %s：%+v", key, item)
		}
	}
	if item["enabled"] != false {
		t.Fatalf("enabled 应当透传 false：%v", item["enabled"])
	}
	if item["document_count"] != 7 || item["total_size_bytes"] != 2048 {
		t.Fatalf("计数不对：%+v", item)
	}
	if item["index_model"] != "text-embedding-3-small" || item["chat_model"] != "gpt-4o" {
		t.Fatalf("模型覆盖没解出来：%+v", item)
	}
	config, ok := item["config"].(map[string]any)
	if !ok || config["index_model"] != "text-embedding-3-small" {
		t.Fatalf("config 应当是对象：%+v", item["config"])
	}
	if item["created_at"] != "2026-01-02T03:04:05Z" {
		t.Fatalf("时间格式不对：%v", item["created_at"])
	}
	if item["updated_at"] != "" {
		t.Fatalf("nil 时间应当空串：%v", item["updated_at"])
	}
}

func TestSerializeKnowledgeBaseDefaults(t *testing.T) {
	// 最小行：缺 enabled / config / description / 计数都应给出安全默认值。
	item := SerializeKnowledgeBase(map[string]any{"id": "kb-2", "name": "n"})
	if item["enabled"] != true {
		t.Fatalf("enabled 缺省应当 true（Python: value is None → True）：%v", item["enabled"])
	}
	if item["description"] != "" || item["error_message"] != "" {
		t.Fatalf("字符串缺省应当空：%+v", item)
	}
	if item["document_count"] != 0 || item["total_size_bytes"] != 0 || item["credits_consumed"] != 0 {
		t.Fatalf("计数缺省应当 0：%+v", item)
	}
	if item["index_model"] != "" || item["chat_model"] != "" {
		t.Fatalf("没有 config 时模型应当空：%+v", item)
	}
	if item["config"] != nil {
		t.Fatalf("没有 config 时应当是 nil：%+v", item["config"])
	}
}

func TestSerializeKnowledgeBaseConfigAsMap(t *testing.T) {
	// 驱动直接给 map（JSONB 解码成 map）也要认。
	item := SerializeKnowledgeBase(map[string]any{
		"id": "kb-3", "name": "n",
		"config": map[string]any{"chat_model": "gpt-4o-mini"},
	})
	if item["chat_model"] != "gpt-4o-mini" {
		t.Fatalf("map 形态的 config 没解出来：%+v", item["chat_model"])
	}
}

func TestListKnowledgeBasesLocalWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	result := ListKnowledgeBasesLocal(context.Background(), "u1", "1")
	if result["count"] != 0 {
		t.Fatalf("没有数据库时 count 应当是 0：%+v", result)
	}
	items, ok := result["knowledge_bases"].([]map[string]any)
	if !ok || len(items) != 0 {
		t.Fatalf("应当是空列表：%+v", result["knowledge_bases"])
	}
}

func TestKBTenantString(t *testing.T) {
	if got := kbTenantString(nil); got != "" {
		t.Fatalf("nil claims 应当空串：%q", got)
	}
}

func TestDecodeJSONMap(t *testing.T) {
	if got := decodeJSONMap(`{"a":1}`); got == nil || got["a"] != float64(1) {
		t.Fatalf("解析失败：%+v", got)
	}
	if got := decodeJSONMap("  "); got != nil {
		t.Fatalf("空串应当 nil：%+v", got)
	}
	if got := decodeJSONMap("{broken"); got != nil {
		t.Fatalf("坏 JSON 应当 nil：%+v", got)
	}
	// 坏 JSON 时 asAnyMap 也要返回 nil 而不是 panic。
	if got := asAnyMap([]byte("{broken")); got != nil {
		t.Fatalf("坏字节应当 nil：%+v", got)
	}
}

func TestSerializeKnowledgeBaseJSONRoundTrip(t *testing.T) {
	item := SerializeKnowledgeBase(map[string]any{
		"id": "kb-4", "name": "n", "config": `{"index_model":"m"}`,
	})
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("反序列化失败：%v", err)
	}
	if decoded["index_model"] != "m" {
		t.Fatalf("往返后模型丢失：%+v", decoded)
	}
}
