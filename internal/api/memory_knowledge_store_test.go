package api

import (
	"context"
	"testing"
	"time"
)

func TestMemoryToolStoreRememberAndRecall(t *testing.T) {
	db := &fakeSubagentToolDB{}
	store := &memoryToolStore{store: db, tenant: "1", userID: "u1"}

	remembered, err := store.Remember(context.Background(), "timezone", "Asia/Shanghai", "preference")
	if err != nil || remembered["ok"] != true {
		t.Fatalf("Remember: %v %+v", err, remembered)
	}
	if db.executes != 1 {
		t.Fatalf("应写入一次：%d", db.executes)
	}

	db.all = []map[string]any{{
		"id": "m1", "slot": "preference", "item_key": "timezone",
		"item_value": "Asia/Shanghai", "confidence": 0.9,
		"access_count": 1, "last_accessed_at": time.Now(), "updated_at": time.Now(),
	}}
	recalled, err := store.Recall(context.Background(), "host", "preference")
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if recalled["count"] != 1 {
		t.Fatalf("Recall: %+v", recalled)
	}
}

func TestMemoryToolStoreSearchMergesSummaries(t *testing.T) {
	db := &fakeSubagentToolDB{all: []map[string]any{{
		"id": "m1", "slot": "fact", "item_key": "editor", "item_value": "vim",
		"confidence": 0.8, "updated_at": time.Now(), "content": "偏好 vim", "created_at": time.Now(),
	}}}
	store := &memoryToolStore{store: db, tenant: "1", userID: "u1"}

	result, err := store.Search(context.Background(), "vim", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if result["count"] != 2 {
		t.Fatalf("应合并 L2 + L3：%+v", result)
	}
}

func TestMemoryToolStoreForget(t *testing.T) {
	db := &fakeSubagentToolDB{}
	store := &memoryToolStore{store: db, tenant: "1", userID: "u1"}

	result, err := store.Forget(context.Background(), "timezone", "")
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if result["ok"] != true || result["deleted"] != int64(1) {
		t.Fatalf("Forget: %+v", result)
	}
}

func TestKnowledgeToolStoreListFilters(t *testing.T) {
	db := &fakeSubagentToolDB{all: []map[string]any{
		{"id": "kb1", "name": "Wiki Docs", "visibility": "public", "created_at": time.Now()},
		{"id": "kb2", "name": "Notes", "visibility": "private", "created_at": time.Now()},
	}}
	store := &knowledgeToolStore{store: db, tenant: "1", userID: "u1"}

	result, err := store.List(context.Background(), "wiki", 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if result["count"] != 1 {
		t.Fatalf("List: %+v", result)
	}
}

func TestKnowledgeToolStoreSearch(t *testing.T) {
	db := &fakeSubagentToolDB{
		one: map[string]any{"id": "kb1", "user_id": "u1", "visibility": "private", "tenant_id": 1},
		all: []map[string]any{{
			"id": "d1", "name": "guide.md", "file_type": "md", "page_count": 3, "created_at": time.Now(),
		}},
	}
	store := &knowledgeToolStore{store: db, tenant: "1", userID: "u1"}

	result, err := store.Search(context.Background(), "kb1", "guide", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if result["ok"] != true || result["count"] != 1 {
		t.Fatalf("Search: %+v", result)
	}
}

func TestKnowledgeToolStoreSearchDeniesOtherUser(t *testing.T) {
	db := &fakeSubagentToolDB{one: map[string]any{
		"id": "kb1", "user_id": "other", "visibility": "private", "tenant_id": 1,
	}}
	store := &knowledgeToolStore{store: db, tenant: "1", userID: "u1"}

	result, err := store.Search(context.Background(), "kb1", "x", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if result["ok"] != false {
		t.Fatalf("应拒绝跨用户：%+v", result)
	}
}
