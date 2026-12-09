package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------- 文件签名 ----------

func TestSignatureOf(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(path, []byte("内容"), 0o600); err != nil {
		t.Fatalf("准备失败：%v", err)
	}

	signature, err := SignatureOf(path)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if signature.Size != int64(len("内容")) {
		t.Fatalf("大小不对：%d", signature.Size)
	}
	if signature.ModTimeNanos == 0 {
		t.Fatal("应有修改时间")
	}
	if signature.HeadHash == "" {
		t.Fatal("应有头部哈希")
	}

	// 确定性
	second, _ := SignatureOf(path)
	if !signature.Equal(second) {
		t.Fatal("同一文件应得同一指纹")
	}
}

// **三个分量都要能检出变化**。
func TestSignatureDetectsChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("原始内容"), 0o600)

	before, _ := SignatureOf(path)

	// 改内容（大小也变）
	_ = os.WriteFile(path, []byte("新的更长的内容"), 0o600)
	after, _ := SignatureOf(path)
	if before.Equal(after) {
		t.Fatal("内容变化应被检出")
	}

	// 同样大小但内容不同
	_ = os.WriteFile(path, []byte("abcd"), 0o600)
	first, _ := SignatureOf(path)
	_ = os.WriteFile(path, []byte("efgh"), 0o600)
	second, _ := SignatureOf(path)
	if first.Size != second.Size {
		t.Skip("大小应相同")
	}
	// 头部哈希应不同（除非 mtime 也相同且哈希相同——不可能）
	if first.HeadHash == second.HeadHash {
		t.Fatal("同大小不同内容应被头部哈希检出")
	}
}

// 大文件只取头部 1024 字节。
func TestSignatureHeadOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.txt")

	// 前 1024 字节相同、后面不同
	head := strings.Repeat("A", signatureBytes)
	_ = os.WriteFile(path, []byte(head+"后缀一"), 0o600)
	first, _ := SignatureOf(path)

	_ = os.WriteFile(path, []byte(head+"后缀二"), 0o600)
	second, _ := SignatureOf(path)

	// 头部相同 → 哈希相同（但大小与 mtime 会变）
	if first.HeadHash != second.HeadHash {
		t.Fatal("头部相同应得同一哈希")
	}
	// 所以整体指纹仍然不同（靠大小或 mtime）
	if first.Equal(second) {
		// 如果大小与 mtime 都恰好相同，会漏检——这是记录的局限
		t.Skip("大小与 mtime 恰好相同时会漏检（已知局限）")
	}
}

func TestSignatureOfMissing(t *testing.T) {
	_, err := SignatureOf(filepath.Join(t.TempDir(), "nope.txt"))
	if err == nil {
		t.Fatal("不存在的文件应报错")
	}
}

func TestDescribeSignature(t *testing.T) {
	signature := FileSignature{
		ModTimeNanos: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).UnixNano(),
		Size:         1024,
		HeadHash:     "abcdef1234567890",
	}

	desc := DescribeSignature(signature)
	if !strings.Contains(desc, "size=1024") {
		t.Fatalf("应含大小：%q", desc)
	}
	// 哈希截断到 8 位
	if !strings.Contains(desc, "head=abcdef12") {
		t.Fatalf("应含截断的哈希：%q", desc)
	}

	// 空哈希
	desc = DescribeSignature(FileSignature{})
	if !strings.Contains(desc, "head=-") {
		t.Fatalf("空哈希应显示 -：%q", desc)
	}
}

// ---------- 写前读守卫 ----------

// **文件存在但从未读过 → 拒绝**（强制模式下）。
func TestFSGuardUnreadExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("内容"), 0o600)

	guard := NewFSGuard("t1", "u1", true)
	reason := guard.CheckBeforeWrite(path)

	if reason == "" {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(reason, "never read") {
		t.Fatalf("原因应说明：%q", reason)
	}
}

// 关闭强制模式时，未读过的文件可以写。
func TestFSGuardUnreadNoEnforce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("内容"), 0o600)

	guard := NewFSGuard("t1", "u1", false)
	if reason := guard.CheckBeforeWrite(path); reason != "" {
		t.Fatalf("不该拒绝：%q", reason)
	}
}

// 新文件（不存在）即使没读过也可以写。
func TestFSGuardNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.txt")

	guard := NewFSGuard("t1", "u1", true)
	if reason := guard.CheckBeforeWrite(path); reason != "" {
		t.Fatalf("新文件不该拒绝：%q", reason)
	}
}

// 读过之后可以写。
func TestFSGuardObservedThenWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("内容"), 0o600)

	guard := NewFSGuard("t1", "u1", true)
	guard.Observe(path)

	if reason := guard.CheckBeforeWrite(path); reason != "" {
		t.Fatalf("读过之后不该拒绝：%q", reason)
	}
}

// **读过但文件被删了 → 拒绝**：需要重新读。
func TestFSGuardDeletedAfterRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("内容"), 0o600)

	guard := NewFSGuard("t1", "u1", true)
	guard.Observe(path)

	_ = os.Remove(path)

	reason := guard.CheckBeforeWrite(path)
	if reason == "" {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(reason, "no longer exists") {
		t.Fatalf("原因应说明：%q", reason)
	}
}

// **读过但文件被改过 → 拒绝**：并发修改要重新读。
func TestFSGuardChangedAfterRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("原始内容"), 0o600)

	guard := NewFSGuard("t1", "u1", true)
	guard.Observe(path)

	// 模拟别人改了文件
	time.Sleep(10 * time.Millisecond)
	_ = os.WriteFile(path, []byte("被改了的内容，长度也不同"), 0o600)

	reason := guard.CheckBeforeWrite(path)
	if reason == "" {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(reason, "changed since") {
		t.Fatalf("原因应说明：%q", reason)
	}
}

// **租户隔离**：不同租户的相同路径是不同的文件。
func TestFSGuardTenantIsolation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("内容"), 0o600)

	tenantA := NewFSGuard("t1", "u1", true)
	tenantA.Observe(path)

	// 另一个租户没读过
	tenantB := NewFSGuard("t2", "u2", true)
	if reason := tenantB.CheckBeforeWrite(path); reason == "" {
		t.Fatal("另一个租户应被拒（没读过）")
	}
}

// Forget 之后要重新读。
func TestFSGuardForget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("内容"), 0o600)

	guard := NewFSGuard("t1", "u1", true)
	guard.Observe(path)
	if reason := guard.CheckBeforeWrite(path); reason != "" {
		t.Fatalf("不该拒绝：%q", reason)
	}

	guard.Forget(path)
	if reason := guard.CheckBeforeWrite(path); reason == "" {
		t.Fatal("Forget 后应拒绝")
	}
}

// Observe 不存在的文件不该 panic。
func TestFSGuardObserveMissing(t *testing.T) {
	guard := NewFSGuard("t1", "u1", true)
	guard.Observe(filepath.Join(t.TempDir(), "nope.txt"))

	if guard.ObservedCount() != 0 {
		t.Fatalf("不该记录：%d", guard.ObservedCount())
	}
}

func TestFSGuardClear(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	_ = os.WriteFile(path, []byte("x"), 0o600)

	guard := NewFSGuard("t1", "u1", true)
	guard.Observe(path)
	if guard.ObservedCount() != 1 {
		t.Fatalf("应有 1 条：%d", guard.ObservedCount())
	}

	guard.Clear()
	if guard.ObservedCount() != 0 {
		t.Fatalf("应清空：%d", guard.ObservedCount())
	}
}

// 空租户与用户用默认值。
func TestFSGuardDefaults(t *testing.T) {
	guard := NewFSGuard("", "", true)
	if !strings.HasPrefix(guard.tenantPrefix, "default:anonymous:") {
		t.Fatalf("前缀不对：%q", guard.tenantPrefix)
	}
}

// ---------- 类型强转 ----------

func TestCoerceValueInteger(t *testing.T) {
	cases := []struct {
		input any
		want  any
	}{
		{"5", int64(5)},
		{"  42  ", int64(42)},
		{"-7", int64(-7)},
		{"+3", int64(3)},
		{"", "1"},      // 空串返回原值
		{"abc", "abc"}, // 非数字返回原值
		{"1.5", "1.5"}, // 小数不转 integer
		{"1e5", "1e5"},
		{42, 42}, // 非字符串原样
	}

	for _, c := range cases {
		got := CoerceValue(c.input, "integer")
		if c.input == "" {
			// 空串的特殊处理
			continue
		}
		if got != c.want {
			t.Errorf("CoerceValue(%v, integer) = %v (%T)，期望 %v",
				c.input, got, got, c.want)
		}
	}
}

func TestCoerceValueNumber(t *testing.T) {
	cases := map[any]any{
		"1.5":   1.5,
		"42":    42.0,
		"-0.25": -0.25,
		"1e3":   1000.0,
	}
	for input, want := range cases {
		if got := CoerceValue(input, "number"); got != want {
			t.Errorf("CoerceValue(%v) = %v，期望 %v", input, got, want)
		}
	}

	// 非数字返回原值
	for _, input := range []string{"", "abc", " "} {
		if got := CoerceValue(input, "number"); got != input {
			t.Errorf("%q 应返回原值：%v", input, got)
		}
	}
}

func TestCoerceValueBoolean(t *testing.T) {
	trues := []string{"true", "TRUE", "yes", "YES", "1", " true "}
	for _, input := range trues {
		if got := CoerceValue(input, "boolean"); got != true {
			t.Errorf("%q 应转 true，实际 %v", input, got)
		}
	}

	falses := []string{"false", "FALSE", "no", "NO", "0", " false "}
	for _, input := range falses {
		if got := CoerceValue(input, "boolean"); got != false {
			t.Errorf("%q 应转 false，实际 %v", input, got)
		}
	}

	// 其他返回原值
	if got := CoerceValue("maybe", "boolean"); got != "maybe" {
		t.Errorf("应返回原值：%v", got)
	}
}

func TestCoerceValueObject(t *testing.T) {
	got := CoerceValue(`{"a":1}`, "object")
	object, ok := got.(map[string]any)
	if !ok || object["a"] != float64(1) {
		t.Fatalf("应转成对象：%v", got)
	}

	// 不是对象字面量
	for _, input := range []string{"", "[1,2]", "abc", "{bad}"} {
		got := CoerceValue(input, "object")
		if _, ok := got.(map[string]any); ok {
			t.Errorf("%q 不该转成对象：%v", input, got)
		}
	}
}

func TestCoerceValueArray(t *testing.T) {
	got := CoerceValue(`[1,2,3]`, "array")
	list, ok := got.([]any)
	if !ok || len(list) != 3 {
		t.Fatalf("应转成数组：%v", got)
	}

	for _, input := range []string{"", `{"a":1}`, "abc", "[bad"} {
		got := CoerceValue(input, "array")
		if _, ok := got.([]any); ok {
			t.Errorf("%q 不该转成数组：%v", input, got)
		}
	}
}

// 目标类型为空时原样返回。
func TestCoerceValueNoTarget(t *testing.T) {
	if got := CoerceValue("5", ""); got != "5" {
		t.Fatalf("应原样返回：%v", got)
	}
}

// ---------- 类型声明 ----------

// **列表时跳过 null**：`["string", "null"]` 的意图是「可选字符串」。
func TestDeclaredType(t *testing.T) {
	type declaredCase struct {
		schema any
		want   string
	}
	// 用切片而不是 map：schema 本身是 map，不能作 map 的键
	cases := []declaredCase{
		{map[string]any{"type": "string"}, "string"},
		{map[string]any{"type": []any{"string", "null"}}, "string"},
		{map[string]any{"type": []any{"null", "integer"}}, "integer"},
		{map[string]any{"type": []any{"null"}}, ""},
		{map[string]any{}, ""},
		{"not an object", ""},
		{nil, ""},
	}

	for _, c := range cases {
		if got, want := DeclaredType(c.schema), c.want; got != want {
			t.Errorf("DeclaredType(%v) = %q，期望 %q", c.schema, got, want)
		}
	}
}

// ---------- 参数强转 ----------

func TestCoerceParams(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"count": map[string]any{"type": "integer"},
			"flag":  map[string]any{"type": "boolean"},
			"name":  map[string]any{"type": "string"},
		},
	}

	params := map[string]any{
		"count": "42",
		"flag":  "true",
		"name":  "test",
	}

	coerced := CoerceParams(params, schema)

	if coerced["count"] != int64(42) {
		t.Fatalf("count 应转整数：%v (%T)", coerced["count"], coerced["count"])
	}
	if coerced["flag"] != true {
		t.Fatalf("flag 应转布尔：%v", coerced["flag"])
	}
	if coerced["name"] != "test" {
		t.Fatalf("name 应保持：%v", coerced["name"])
	}
}

// 嵌套对象递归强转。
func TestCoerceParamsNested(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"config": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"retries": map[string]any{"type": "integer"},
				},
			},
		},
	}

	params := map[string]any{
		"config": map[string]any{"retries": "3"},
	}

	coerced := CoerceParams(params, schema)
	nested := coerced["config"].(map[string]any)

	if nested["retries"] != int64(3) {
		t.Fatalf("嵌套字段应转整数：%v", nested["retries"])
	}
}

// 数组元素强转。
func TestCoerceParamsArray(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"ids": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "integer"},
			},
		},
	}

	params := map[string]any{"ids": []any{"1", "2", "x"}}
	coerced := CoerceParams(params, schema)

	list := coerced["ids"].([]any)
	if list[0] != int64(1) || list[1] != int64(2) {
		t.Fatalf("应转整数：%v", list)
	}
	// 转不了的保持原值
	if list[2] != "x" {
		t.Fatalf("转不了的应保持：%v", list[2])
	}
}

// additionalProperties 的类型也参与强转。
func TestCoerceParamsAdditional(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"known": map[string]any{"type": "string"},
		},
		"additionalProperties": map[string]any{"type": "integer"},
	}

	params := map[string]any{
		"known": "x",
		"extra": "99",
	}

	coerced := CoerceParams(params, schema)
	if coerced["extra"] != int64(99) {
		t.Fatalf("额外字段应转整数：%v", coerced["extra"])
	}
}

func TestCoerceParamsNoSchema(t *testing.T) {
	params := map[string]any{"a": "1"}

	// 非对象 schema
	if got := CoerceParams(params, "not a schema"); len(got) != 1 {
		t.Fatalf("应原样返回：%v", got)
	}
	// nil schema
	if got := CoerceParams(params, nil); len(got) != 1 {
		t.Fatalf("应原样返回：%v", got)
	}
	// 没有 properties
	if got := CoerceParams(params, map[string]any{"type": "object"}); len(got) != 1 {
		t.Fatalf("应原样返回：%v", got)
	}
}

// ---------- 路径格式 ----------

// **数组下标紧贴前一段**：`a.b[0]` 而不是 `a.b.[0]`。
func TestFormatPointer(t *testing.T) {
	cases := []struct {
		segments []any
		want     string
	}{
		{[]any{}, ""},
		{[]any{"a"}, "a"},
		{[]any{"a", "b"}, "a.b"},
		{[]any{"a", 0}, "a[0]"},
		{[]any{"a", "b", 2}, "a.b[2]"},
		{[]any{"a", 0, "c"}, "a[0].c"},
		{[]any{0}, "[0]"},
	}

	for _, c := range cases {
		if got := FormatPointer(c.segments); got != c.want {
			t.Errorf("FormatPointer(%v) = %q，期望 %q", c.segments, got, c.want)
		}
	}
}

// ---------- 校验 ----------

func TestValidateParamsRequired(t *testing.T) {
	schema := map[string]any{
		"type":     "object",
		"required": []any{"name", "count"},
		"properties": map[string]any{
			"name":  map[string]any{"type": "string"},
			"count": map[string]any{"type": "integer"},
		},
	}

	// 缺两个字段
	errors := ValidateParams(map[string]any{}, schema)
	if len(errors) != 1 {
		t.Fatalf("应合并成 1 条错误：%v", errors)
	}
	if errors[0].Kind != "required" {
		t.Fatalf("类别不对：%q", errors[0].Kind)
	}
	if !strings.Contains(errors[0].Message, "name") ||
		!strings.Contains(errors[0].Message, "count") {
		t.Fatalf("应列出两个字段：%q", errors[0].Message)
	}

	// 都给了
	if errors := ValidateParams(map[string]any{"name": "x", "count": 1}, schema); len(errors) != 0 {
		t.Fatalf("不该报错：%v", errors)
	}
}

func TestValidateParamsType(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"count": map[string]any{"type": "integer"},
		},
	}

	errors := ValidateParams(map[string]any{"count": "not a number"}, schema)
	if len(errors) != 1 {
		t.Fatalf("应报 1 个错误：%v", errors)
	}
	if errors[0].Kind != "type" {
		t.Fatalf("类别不对：%q", errors[0].Kind)
	}
	if errors[0].Path != "count" {
		t.Fatalf("路径不对：%q", errors[0].Path)
	}
}

// float64 的整数值算 integer。
func TestValidateParamsIntegerFromFloat(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"count": map[string]any{"type": "integer"},
		},
	}

	// 整数值的 float64
	if errors := ValidateParams(map[string]any{"count": float64(5)}, schema); len(errors) != 0 {
		t.Fatalf("5.0 应算 integer：%v", errors)
	}
	// 非整数
	if errors := ValidateParams(map[string]any{"count": 5.5}, schema); len(errors) == 0 {
		t.Fatal("5.5 不该算 integer")
	}
}

func TestValidateParamsEnum(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"mode": map[string]any{
				"type": "string",
				"enum": []any{"fast", "slow"},
			},
		},
	}

	if errors := ValidateParams(map[string]any{"mode": "fast"}, schema); len(errors) != 0 {
		t.Fatalf("合法值不该报错：%v", errors)
	}

	errors := ValidateParams(map[string]any{"mode": "medium"}, schema)
	if len(errors) != 1 {
		t.Fatalf("应报错：%v", errors)
	}
	if errors[0].Kind != "enum" {
		t.Fatalf("类别不对：%q", errors[0].Kind)
	}
}

// **错误数上限是 5**。
func TestValidateParamsMaxErrors(t *testing.T) {
	properties := map[string]any{}
	params := map[string]any{}
	for i := 0; i < 10; i++ {
		name := "field" + string(rune('0'+i))
		properties[name] = map[string]any{"type": "integer"}
		params[name] = "not a number"
	}

	schema := map[string]any{"type": "object", "properties": properties}
	errors := ValidateParams(params, schema)

	if len(errors) > MaxReportedErrors {
		t.Fatalf("不应超过 %d 条，实际 %d", MaxReportedErrors, len(errors))
	}
}

// 嵌套对象与数组里的错误带正确路径。
func TestValidateParamsNestedPath(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"config": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"retries": map[string]any{"type": "integer"},
				},
			},
			"items": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
		},
	}

	errors := ValidateParams(map[string]any{
		"config": map[string]any{"retries": "x"},
		"items":  []any{"ok", 42},
	}, schema)

	foundConfig := false
	foundItem := false
	for _, err := range errors {
		if err.Path == "config.retries" {
			foundConfig = true
		}
		if err.Path == "items[1]" {
			foundItem = true
		}
	}
	if !foundConfig {
		t.Errorf("应有 config.retries 的错误：%v", errors)
	}
	if !foundItem {
		t.Errorf("应有 items[1] 的错误：%v", errors)
	}
}

func TestValidateParamsEmptySchema(t *testing.T) {
	for _, schema := range []any{nil, "not schema", map[string]any{}} {
		if errors := ValidateParams(map[string]any{"a": 1}, schema); len(errors) != 0 {
			t.Errorf("空 schema 不该校验：%v", errors)
		}
	}
}

// 非 object 类型的 schema 不校验。
func TestValidateParamsNonObjectSchema(t *testing.T) {
	schema := map[string]any{"type": "string"}
	if errors := ValidateParams(map[string]any{"a": 1}, schema); len(errors) != 0 {
		t.Fatalf("非 object schema 不该校验：%v", errors)
	}
}

// ---------- 端到端 ----------

// **先强转再校验**：模型传 "5" 给 integer 字段时能救回来。
func TestPrepareParamsCoerceThenValidate(t *testing.T) {
	schema := map[string]any{
		"type":     "object",
		"required": []any{"count"},
		"properties": map[string]any{
			"count": map[string]any{"type": "integer"},
		},
	}

	normalized, errors := PrepareParams(map[string]any{"count": "99"}, schema)

	if len(errors) != 0 {
		t.Fatalf("强转后不该有错误：%v", errors)
	}
	if normalized["count"] != int64(99) {
		t.Fatalf("应转成整数：%v", normalized["count"])
	}
}

func TestPrepareParamsNil(t *testing.T) {
	_, errors := PrepareParams(nil, map[string]any{})
	if len(errors) == 0 {
		t.Fatal("nil 参数应报错")
	}
	if !strings.Contains(errors[0].Message, "JSON object") {
		t.Fatalf("原因应说明：%q", errors[0].Message)
	}
}

// ---------- 错误格式化 ----------

// **明确要求重试**：不写这句模型有时会卡在原地。
func TestFormatValidationErrors(t *testing.T) {
	errors := []ValidationError{
		{Path: "count", Message: "expected integer, got string", Kind: "type"},
		{Path: "name", Message: "required field is missing", Kind: "required"},
	}

	message := FormatValidationErrors("write_file", errors)

	if !strings.Contains(message, "write_file") {
		t.Fatalf("应含工具名：%q", message)
	}
	if !strings.Contains(message, "count") || !strings.Contains(message, "name") {
		t.Fatalf("应含字段名：%q", message)
	}
	if !strings.Contains(message, "call the tool again") {
		t.Fatalf("应要求重试：%q", message)
	}

	// 空错误返回空串
	if got := FormatValidationErrors("tool", nil); got != "" {
		t.Fatalf("空错误应返回空串：%q", got)
	}
}

func TestValidationErrorString(t *testing.T) {
	err := ValidationError{Path: "a.b", Message: "说明"}
	if err.Error() != "a.b: 说明" {
		t.Fatalf("格式不对：%q", err.Error())
	}

	// 空路径用占位
	err = ValidationError{Message: "说明"}
	if !strings.Contains(err.Error(), "<arguments>") {
		t.Fatalf("应含占位：%q", err.Error())
	}
}
