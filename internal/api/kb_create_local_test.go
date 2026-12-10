package api

import (
	"context"
	"net/http"
	"testing"
)

func TestCreateKnowledgeBaseValidatesName(t *testing.T) {
	result := CreateKnowledgeBaseLocal(context.Background(),
		KBCreateRequest{Name: "   "}, "u1", "1")
	if result.Status != http.StatusBadRequest {
		t.Fatalf("空名应当 400：%+v", result)
	}
	if result.Error != "name must not be empty" {
		t.Fatalf("错误文案不对：%s", result.Error)
	}
}

func TestCreateKnowledgeBaseValidatesVisibility(t *testing.T) {
	for _, bad := range []string{"shared", "PRIVATE", "tenant-only"} {
		result := CreateKnowledgeBaseLocal(context.Background(),
			KBCreateRequest{Name: "n", Visibility: bad}, "u1", "1")
		if result.Status != http.StatusBadRequest || result.Code != "invalid_visibility" {
			t.Fatalf("%q 应当被判非法：%+v", bad, result)
		}
	}
	// 三种合法值不该在这一步被拒（会走到 db 检查）。
	for _, good := range []string{"private", "public", "tenant"} {
		result := CreateKnowledgeBaseLocal(context.Background(),
			KBCreateRequest{Name: "n", Visibility: good}, "u1", "1")
		if result.Code == "invalid_visibility" {
			t.Fatalf("%q 应当合法：%+v", good, result)
		}
	}
}

func TestCreateKnowledgeBaseRequiresDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	result := CreateKnowledgeBaseLocal(context.Background(),
		KBCreateRequest{Name: "n"}, "u1", "1")
	if result.Status != http.StatusServiceUnavailable || result.Code != "db_unavailable" {
		t.Fatalf("没有数据库应当 503：%+v", result)
	}
}

func TestIsAllowedKBVisibility(t *testing.T) {
	for _, good := range []string{"private", "public", "tenant"} {
		if !isAllowedKBVisibility(good) {
			t.Fatalf("%q 应当允许", good)
		}
	}
	for _, bad := range []string{"", "shared", "Private"} {
		if isAllowedKBVisibility(bad) {
			t.Fatalf("%q 不该允许", bad)
		}
	}
}

func TestItoaKB(t *testing.T) {
	cases := map[int]string{0: "0", 7: "7", 42: "42", 1234: "1234", -5: "-5"}
	for input, want := range cases {
		if got := itoaKB(input); got != want {
			t.Fatalf("%d → %q，期望 %q", input, got, want)
		}
	}
}

func TestKBInsertSQLShape(t *testing.T) {
	// 插入语句的 status/config 是硬编码值，参数只有 9 个——加参数时这条会失败。
	// 注意 $9 出现两次（created_at/updated_at 共用同一个时间参数），
	// 所以数的是**最大参数号**而不是出现次数。
	if maxKBPlaceholder(kbInsertSQL) != 9 {
		t.Fatalf("插入语句参数个数变了：%d", maxKBPlaceholder(kbInsertSQL))
	}
	for _, want := range []string{"'{}'::jsonb", "created_at", "updated_at"} {
		if !containsText(kbInsertSQL, want) {
			t.Fatalf("插入语句缺 %q：%s", want, kbInsertSQL)
		}
	}
}

// maxKBPlaceholder 返回语句里最大的 $n 参数号。
func maxKBPlaceholder(sql string) int {
	max := 0
	for i := 0; i < len(sql); i++ {
		if sql[i] != '$' {
			continue
		}
		value := 0
		j := i + 1
		for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
			value = value*10 + int(sql[j]-'0')
			j++
		}
		if value > max {
			max = value
		}
	}
	return max
}
