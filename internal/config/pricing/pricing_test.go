package pricing

import "testing"

func TestLoadEmbedded(t *testing.T) {
	sources, err := Load()
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(sources) < 6 {
		t.Fatalf("价格源数量 = %d，明显偏少", len(sources))
	}
	for _, source := range sources {
		if source.Parser == "" || source.URL == "" {
			t.Fatalf("存在空字段：%+v", source)
		}
	}
}

// 顺序决定交叉验证的采信优先级，必须与数据文件的出现顺序一致。
func TestLoadPreservesOrder(t *testing.T) {
	sources, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"https://configs.portkey.ai/pricing/openai.json",
		"https://configs.portkey.ai/pricing/anthropic.json",
		"https://configs.portkey.ai/pricing/google.json",
		"https://configs.portkey.ai/pricing/deepseek.json",
		"https://www.llmrates.ai/api/dataset",
		"https://pricetoken.ai/api/v1/text",
	}
	if len(sources) != len(want) {
		t.Fatalf("数量 = %d，期望 %d", len(sources), len(want))
	}
	for index := range want {
		if sources[index].URL != want[index] {
			t.Fatalf("第 %d 个源 = %q，期望 %q", index, sources[index].URL, want[index])
		}
	}
}

func TestParseRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"没有 sources": "[other]\nx = 1\n",
		"parser 非法":  "[sources.x]\nparser = \"csv\"\nurl = \"https://a/b\"\n",
		"url 非绝对":    "[sources.x]\nparser = \"portkey\"\nurl = \"/relative\"\n",
		"重复定义":       "[sources.x]\nparser = \"portkey\"\nurl = \"https://a/b\"\n[sources.x]\nparser = \"portkey\"\nurl = \"https://a/c\"\n",
	}
	for name, data := range cases {
		if _, err := Parse([]byte(data)); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}
