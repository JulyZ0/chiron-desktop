package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// kbStrPtr 取字符串指针（请求体里 nil 表示"字段不出现"）。
//
// 不能叫 `strPtr`：包内 `personas.go` 已有同名函数（语义相反：把指针解成值）。
func kbStrPtr(value string) *string { return &value }

func TestBuildKBUpdateStatementNameOnly(t *testing.T) {
	statement, status, code, message := BuildKBUpdateStatement("kb-1", KBUpdateRequest{
		Name: kbStrPtr("  新名字  "),
	})
	if status != http.StatusOK {
		t.Fatalf("应当可用：%d %s %s", status, code, message)
	}
	if !strings.Contains(statement.SQL, "name = $1") {
		t.Fatalf("列名与占位符不对：%s", statement.SQL)
	}
	if !strings.Contains(statement.SQL, "updated_at = NOW()") {
		t.Fatalf("应当刷新 updated_at：%s", statement.SQL)
	}
	if !strings.HasSuffix(statement.SQL, "WHERE id = $2") {
		t.Fatalf("id 应当是最后一个参数：%s", statement.SQL)
	}
	if len(statement.Args) != 2 {
		t.Fatalf("应当两个参数：%v", statement.Args)
	}
	if statement.Args[0] != "新名字" {
		t.Fatalf("name 应当先 trim：%q", statement.Args[0])
	}
	if statement.Args[1] != "kb-1" {
		t.Fatalf("最后一个参数应当是 kbID：%v", statement.Args[1])
	}
}

func TestBuildKBUpdateStatementAllFields(t *testing.T) {
	statement, status, _, _ := BuildKBUpdateStatement("kb-2", KBUpdateRequest{
		Name:        kbStrPtr("n"),
		Description: kbStrPtr("d"),
		Visibility:  kbStrPtr("tenant"),
	})
	if status != http.StatusOK {
		t.Fatalf("应当可用：%d", status)
	}
	// 三个字段 + id，占位符必须连续编号。
	for _, want := range []string{"name = $1", "description = $2", "visibility = $3", "WHERE id = $4"} {
		if !strings.Contains(statement.SQL, want) {
			t.Fatalf("缺 %q：%s", want, statement.SQL)
		}
	}
	if len(statement.Args) != 4 || statement.Args[2] != "tenant" {
		t.Fatalf("参数不对：%v", statement.Args)
	}
}

func TestBuildKBUpdateStatementEmptyDescriptionAllowed(t *testing.T) {
	statement, status, _, _ := BuildKBUpdateStatement("kb-3", KBUpdateRequest{
		Description: kbStrPtr(""),
	})
	if status != http.StatusOK {
		t.Fatalf("空描述应当允许（清空描述是合法操作）：%d", status)
	}
	if statement.Args[0] != "" {
		t.Fatalf("参数应当是空串：%v", statement.Args)
	}
}

func TestBuildKBUpdateStatementErrors(t *testing.T) {
	cases := []struct {
		name string
		req  KBUpdateRequest
		want string
	}{
		{"空名", KBUpdateRequest{Name: kbStrPtr("   ")}, "invalid_name"},
		{"非法可见性", KBUpdateRequest{Visibility: kbStrPtr("shared")}, "invalid_visibility"},
		{"没有任何字段", KBUpdateRequest{}, "no_fields"},
	}
	for _, tc := range cases {
		_, status, code, message := BuildKBUpdateStatement("kb-1", tc.req)
		if status != http.StatusBadRequest || code != tc.want {
			t.Fatalf("%s 应当 400/%s：%d/%s", tc.name, tc.want, status, code)
		}
		if message == "" {
			t.Fatalf("%s 应当有错误消息", tc.name)
		}
	}
}

func TestUpdateKnowledgeBaseRequiresDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	result := UpdateKnowledgeBaseLocal(context.Background(), "kb-1", "u1",
		KBUpdateRequest{Name: kbStrPtr("n")})
	if result.Status != http.StatusServiceUnavailable || result.Code != "db_unavailable" {
		t.Fatalf("没有数据库应当 503：%+v", result)
	}
}

func TestDeleteKnowledgeBaseRequiresDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	result := DeleteKnowledgeBaseLocal(context.Background(), "kb-1", "u1", false, nil)
	if result.Status != http.StatusServiceUnavailable || result.Code != "db_unavailable" {
		t.Fatalf("没有数据库应当 503：%+v", result)
	}
}

func TestKBUpdateColumnsWhitelist(t *testing.T) {
	// 白名单只允许这三列——多一列就意味着动态 SET 可能被注入。
	if len(kbUpdateColumns) != 3 {
		t.Fatalf("可更新列数量变了：%d", len(kbUpdateColumns))
	}
	for _, forbidden := range []string{"config", "user_id", "tenant_id", "provider", "status", "id"} {
		if _, ok := kbUpdateColumns[forbidden]; ok {
			t.Fatalf("%s 绝对不能出现在可更新列里", forbidden)
		}
	}
}

func TestCurrentKBModelsWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	models := currentKBModels(context.Background(), "kb-1")
	if models["index_model"] != "" || models["chat_model"] != "" {
		t.Fatalf("没有数据库时应当返回空值：%+v", models)
	}
	if len(models) != 2 {
		t.Fatalf("应当正好两个键：%+v", models)
	}
}
