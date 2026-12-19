package toml

import (
	"strings"
	"testing"
)

func TestParseSectionsAndScalars(t *testing.T) {
	data := []byte(`
# 注释行
[paths]
user_data = "C:/data"   # 行内注释
retention_days = 30

[net]
preferred_port = 18600
gateway = '127.0.0.1'
enabled = true
ratio = 0.5
`)

	root, err := Parse(data)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}

	paths, _ := root["paths"].(map[string]any)
	if paths["user_data"] != "C:/data" {
		t.Fatalf("user_data = %v", paths["user_data"])
	}
	if paths["retention_days"] != int64(30) {
		t.Fatalf("retention_days = %v (%T)", paths["retention_days"], paths["retention_days"])
	}

	netcfg, _ := root["net"].(map[string]any)
	if netcfg["preferred_port"] != int64(18600) {
		t.Fatalf("preferred_port = %v", netcfg["preferred_port"])
	}
	if netcfg["gateway"] != "127.0.0.1" {
		t.Fatalf("gateway = %v", netcfg["gateway"])
	}
	if netcfg["enabled"] != true {
		t.Fatalf("enabled = %v", netcfg["enabled"])
	}
	if netcfg["ratio"] != 0.5 {
		t.Fatalf("ratio = %v", netcfg["ratio"])
	}
}

// 引号内的 # 不能被当成注释——路径与 URL 里很常见。
func TestParseKeepsHashInsideQuotes(t *testing.T) {
	root, err := Parse([]byte(`url = "https://example.com/a#frag"`))
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if root["url"] != "https://example.com/a#frag" {
		t.Fatalf("url = %v", root["url"])
	}
}

// 嵌套表名逐级下钻。
func TestParseNestedTables(t *testing.T) {
	root, err := Parse([]byte("[a.b.c]\nkey = 1\n"))
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	a, _ := root["a"].(map[string]any)
	b, _ := a["b"].(map[string]any)
	c, _ := b["c"].(map[string]any)
	if c["key"] != int64(1) {
		t.Fatalf("嵌套解析失败：%v", root)
	}
}

// 数组：元素可为字符串/数字，忽略引号内与嵌套数组里的逗号。
func TestParseArrays(t *testing.T) {
	root, err := Parse([]byte(`names = ["a, b", "c"]
nums = [1, 2, 3]
nested = [[1, 2], [3]]
`))
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	names, _ := root["names"].([]any)
	if len(names) != 2 || names[0] != "a, b" || names[1] != "c" {
		t.Fatalf("names = %v", names)
	}
	nums, _ := root["nums"].([]any)
	if len(nums) != 3 || nums[2] != int64(3) {
		t.Fatalf("nums = %v", nums)
	}
	nested, _ := root["nested"].([]any)
	if len(nested) != 2 {
		t.Fatalf("nested = %v", nested)
	}
}

// 不支持的语法必须报错，而不是静默忽略——静默忽略会让人以为配置生效了。
func TestParseRejectsUnsupportedSyntax(t *testing.T) {
	cases := map[string]string{
		"数组表":    "[[providers]]\nid = 1",
		"内联表":    `x = { a = 1 }`,
		"多行字符串":  `x = """a"""`,
		"缺少等号":   "broken line",
		"字符串未闭合": `x = "abc`,
	}
	for name, data := range cases {
		if _, err := Parse([]byte(data)); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}

// 错误信息要带行号，否则大配置里没法定位。
func TestParseErrorMentionsLine(t *testing.T) {
	_, err := Parse([]byte("[a]\nx = 1\ny = \n"))
	if err == nil {
		t.Fatal("应当报错")
	}
	if !strings.Contains(err.Error(), "第 3 行") {
		t.Fatalf("错误信息应包含行号，实际：%v", err)
	}
}

// 重复键：后者覆盖。配置文件常被叠加（默认 + 现场覆盖），这是有意的宽松。
func TestParseDuplicateKeyLastWins(t *testing.T) {
	root, err := Parse([]byte("x = 1\nx = 2\n"))
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if root["x"] != int64(2) {
		t.Fatalf("x = %v", root["x"])
	}
}

// BOM 不能被泄漏进第一个键名（Windows 编辑器很常见）。
func TestParseStripsBOM(t *testing.T) {
	root, err := Parse(append([]byte{0xEF, 0xBB, 0xBF}, []byte("x = 1\n")...))
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if root["x"] != int64(1) {
		t.Fatalf("BOM 未剥离：%v", root)
	}
}
