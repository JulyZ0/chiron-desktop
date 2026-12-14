package providers

import (
	"strings"
	"testing"
)

// 内嵌数据必须能解析，且 provider 数量符合预期。
func TestLoadEmbedded(t *testing.T) {
	presets, err := Load()
	if err != nil {
		t.Fatalf("加载内嵌数据失败：%v", err)
	}
	if len(presets) < 20 {
		t.Fatalf("provider 数量 = %d，明显偏少（数据文件可能被截断）", len(presets))
	}
	for _, preset := range presets {
		if preset.ID == "" || preset.Label == "" {
			t.Fatalf("存在缺少 id/label 的项：%+v", preset)
		}
		// base_url 允许缺省：custom / 自建这类 provider 由用户填地址。
		if preset.BaseURL != "" && !strings.HasPrefix(preset.BaseURL, "http") {
			t.Fatalf("%s 的 base_url 不是 http(s)：%s", preset.ID, preset.BaseURL)
		}
	}
}

// 顺序必须与数据文件中的出现顺序一致：UI 直接按此展示，排序会改变用户看到的排列。
func TestLoadPreservesFileOrder(t *testing.T) {
	presets, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if presets[0].ID != "openai" {
		t.Fatalf("首个 provider = %q，期望 openai（顺序被打乱）", presets[0].ID)
	}
}

// 关键字段spot check：搬数据最容易丢的就是这些。
func TestLoadSpotChecks(t *testing.T) {
	presets, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Preset{}
	for _, preset := range presets {
		byID[preset.ID] = preset
	}

	openai, ok := byID["openai"]
	if !ok {
		t.Fatal("缺少 openai")
	}
	if openai.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("openai base_url = %q", openai.BaseURL)
	}
	if openai.APIKeyEnv != "OPENAI_API_KEY" || openai.APIKeyPrefix != "sk-" {
		t.Fatalf("openai 密钥字段丢失：%+v", openai)
	}
	if len(openai.ModelPrefixes) == 0 {
		t.Fatal("openai 缺少 model_prefixes")
	}
	if !openai.RequiresKey || !openai.ModelDiscovery {
		t.Fatalf("openai 布尔字段丢失：%+v", openai)
	}

	anthropic, ok := byID["anthropic"]
	if !ok {
		t.Fatal("缺少 anthropic")
	}
	if anthropic.Kind != "anthropic" {
		t.Fatalf("anthropic kind = %q", anthropic.Kind)
	}
	if anthropic.Quality <= 0 {
		t.Fatalf("anthropic quality 丢失：%v", anthropic.Quality)
	}
}

// 非法数据必须报错，而不是产出半个 provider 列表。
func TestParseRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"缺少 providers 段": "[other]\nx = 1\n",
		"缺少 label":       "[providers.x]\nbase_url = \"https://x\"\n",
		"非法 category":    "[providers.x]\nlabel = \"X\"\ncategory = \"nope\"\n",
		"非法 kind":        "[providers.x]\nlabel = \"X\"\nkind = \"grpc\"\n",
		"重复定义":           "[providers.x]\nlabel = \"X\"\n[providers.x]\nlabel = \"Y\"\n",
	}
	for name, data := range cases {
		if _, err := Parse([]byte(data)); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}

// 中文标签必须是可读文本（防线：编码被破坏时这里会失败）。
func TestLabelsAreReadable(t *testing.T) {
	presets, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, preset := range presets {
		if strings.ContainsRune(preset.Label, '\uFFFD') {
			t.Fatalf("%s 的 label 含替换字符（编码损坏）：%q", preset.ID, preset.Label)
		}
	}
}
