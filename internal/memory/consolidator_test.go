package memory

import (
	"strings"
	"testing"
)

// ---------- 抽取式摘要 ----------

func TestExtractSummary(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "我们用 PostgreSQL"},
		{"role": "assistant", "content": "好的"},
	}

	summary := ExtractSummary(messages)
	if !strings.Contains(summary, "[user]: 我们用 PostgreSQL") {
		t.Fatalf("应含用户消息：%q", summary)
	}
	if !strings.Contains(summary, "[assistant]: 好的") {
		t.Fatalf("应含助手消息：%q", summary)
	}
	// 两行
	if strings.Count(summary, "\n") != 1 {
		t.Fatalf("应有两行：%q", summary)
	}
}

// 每条消息取前 200 字符（按 rune），换行转空格。
func TestExtractSummaryTruncates(t *testing.T) {
	long := strings.Repeat("中", 500)
	messages := []map[string]any{{"role": "user", "content": long}}

	summary := ExtractSummary(messages)
	// "[user]: " 是 8 个字符（[ u s e r ] : 空格）+ 200
	runes := []rune(summary)
	if len(runes) != 8+snippetMaxChars {
		t.Fatalf("应为 %d 个字符，实际 %d", 8+snippetMaxChars, len(runes))
	}
}

// 换行要转成空格：摘要会被拼成一行行文本，保留换行会让一条消息占好几行。
func TestExtractSummaryReplacesNewlines(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": "第一行\n第二行\n第三行"}}
	summary := ExtractSummary(messages)

	if strings.Contains(summary, "\n第二行") {
		t.Fatalf("内部换行应被替换：%q", summary)
	}
	if !strings.Contains(summary, "第一行 第二行 第三行") {
		t.Fatalf("应连成一行：%q", summary)
	}
}

func TestExtractSummaryEmpty(t *testing.T) {
	if got := ExtractSummary(nil); got != NoContentMarker {
		t.Fatalf("空输入应返回占位：%q", got)
	}

	// 全空消息
	messages := []map[string]any{
		{"role": "user", "content": ""},
		{"role": "user", "content": "   "},
	}
	if got := ExtractSummary(messages); got != NoContentMarker {
		t.Fatalf("全空应返回占位：%q", got)
	}
}

// role 缺失时默认 user。
func TestExtractSummaryDefaultRole(t *testing.T) {
	messages := []map[string]any{{"content": "内容"}}
	if got := ExtractSummary(messages); !strings.Contains(got, "[user]:") {
		t.Fatalf("应默认 user：%q", got)
	}
}

// ---------- 实体提取 ----------

func TestExtractEntitiesURLs(t *testing.T) {
	text := "访问 https://example.com/path 和 http://test.org"
	entities := ExtractEntities(text)

	urls := entities["urls"]
	if len(urls) != 2 {
		t.Fatalf("应提取 2 个 URL：%v", urls)
	}
}

func TestExtractEntitiesEmails(t *testing.T) {
	entities := ExtractEntities("联系 admin@example.com 或 dev@test.org")
	emails := entities["emails"]

	if len(emails) != 2 {
		t.Fatalf("应提取 2 个邮箱：%v", emails)
	}
}

// 手机号要保证前后不是数字。
func TestExtractEntitiesPhones(t *testing.T) {
	// 正常手机号
	entities := ExtractEntities("电话是 13812345678")
	if len(entities["phones"]) != 1 {
		t.Fatalf("应提取 1 个手机号：%v", entities["phones"])
	}

	// 前后有数字时不该提取（模拟环视的效果）
	entities = ExtractEntities("订单号 99138123456780")
	if len(entities["phones"]) != 0 {
		t.Fatalf("前后有数字不该提取：%v", entities["phones"])
	}

	// 前面是空格可以
	entities = ExtractEntities("号码 13812345678 结束")
	if len(entities["phones"]) != 1 {
		t.Fatalf("前后是空格应提取：%v", entities["phones"])
	}
}

func TestExtractEntitiesPaths(t *testing.T) {
	text := "修改 src/main.go 和 /etc/config.yaml"
	entities := ExtractEntities(text)

	paths := entities["file_paths"]
	if len(paths) < 2 {
		t.Fatalf("应提取至少 2 个路径：%v", paths)
	}
}

func TestExtractEntitiesDates(t *testing.T) {
	entities := ExtractEntities("日期 2026-12-09 和 2025/01/15")
	dates := entities["dates"]

	if len(dates) != 2 {
		t.Fatalf("应提取 2 个日期：%v", dates)
	}
}

func TestExtractEntitiesAmounts(t *testing.T) {
	entities := ExtractEntities("花了 ¥1,234.56 和 $99")
	amounts := entities["amounts"]

	if len(amounts) != 2 {
		t.Fatalf("应提取 2 个金额：%v", amounts)
	}
}

func TestExtractEntitiesIPs(t *testing.T) {
	entities := ExtractEntities("服务器 192.168.1.100 和 10.0.0.1")
	ips := entities["ip_addresses"]

	if len(ips) != 2 {
		t.Fatalf("应提取 2 个 IP：%v", ips)
	}

	// 非法 IP（超过 255）不该提取
	entities = ExtractEntities("无效 999.999.999.999")
	if len(entities["ip_addresses"]) != 0 {
		t.Fatalf("非法 IP 不该提取：%v", entities["ip_addresses"])
	}
}

func TestExtractEntitiesCodeRefs(t *testing.T) {
	entities := ExtractEntities("调用 GatewayRouter.chat() 和 Client.send()")
	refs := entities["code_refs"]

	if len(refs) != 2 {
		t.Fatalf("应提取 2 个代码引用：%v", refs)
	}
	// 格式带括号
	if !strings.HasSuffix(refs[0], "()") {
		t.Fatalf("应带括号：%v", refs)
	}
}

// 只保留有命中的类别——空数组会让下游多一层判断。
func TestExtractEntitiesOmitsEmpty(t *testing.T) {
	entities := ExtractEntities("只是普通文本，没有任何实体")

	for _, key := range EntityKeys {
		if matches, ok := entities[key]; ok && len(matches) > 0 {
			t.Errorf("%q 不该有命中：%v", key, matches)
		}
	}
}

// ---------- 主题提取 ----------

// 显式标注的主题一定比词频推测更准。
func TestExtractTopicsExplicitLine(t *testing.T) {
	text := "topics: 数据库, 选型, 性能"
	topics := ExtractTopics(text)

	if len(topics) != 3 {
		t.Fatalf("应提取 3 个主题：%v", topics)
	}
	if topics[0] != "数据库" {
		t.Fatalf("第一个不对：%q", topics[0])
	}
}

// 中英文冒号都要认。
func TestExtractTopicsColonVariants(t *testing.T) {
	for _, text := range []string{"topics: a, b", "topics：a, b", "Topics: a, b"} {
		topics := ExtractTopics(text)
		if len(topics) != 2 {
			t.Errorf("%q 应提取 2 个：%v", text, topics)
		}
	}
}

// 中英文分隔符都要认。
func TestExtractTopicsSeparators(t *testing.T) {
	text := "topics: a、b，c,d;e"
	topics := ExtractTopics(text)

	if len(topics) != 5 {
		t.Fatalf("应提取 5 个：%v", topics)
	}
}

// 显式主题最多 5 个。
func TestExtractTopicsMaxFive(t *testing.T) {
	text := "topics: a,b,c,d,e,f,g,h"
	topics := ExtractTopics(text)

	if len(topics) != maxTopics {
		t.Fatalf("应截到 %d 个，实际 %d", maxTopics, len(topics))
	}
}

// 没有显式标注时按词频。
func TestExtractTopicsByFrequency(t *testing.T) {
	// "database" 出现 3 次，"design" 出现 2 次
	text := "database design database schema database design"
	topics := ExtractTopics(text)

	if len(topics) < 2 {
		t.Fatalf("应提取至少 2 个：%v", topics)
	}
	if topics[0] != "database" {
		t.Fatalf("最高频的应排第一：%v", topics)
	}
}

// 只出现一次的词多半是噪音。
func TestExtractTopicsMinFrequency(t *testing.T) {
	text := "alpha beta gamma delta"
	topics := ExtractTopics(text)

	if len(topics) != 0 {
		t.Fatalf("都只出现一次不该提取：%v", topics)
	}
}

// 中文 2-4 字也能作为候选词。
func TestExtractTopicsChinese(t *testing.T) {
	text := "数据库 数据库 性能 性能 优化"
	topics := ExtractTopics(text)

	if len(topics) < 2 {
		t.Fatalf("应提取中文主题：%v", topics)
	}
}

func TestExtractTopicsEmpty(t *testing.T) {
	if got := ExtractTopics(""); len(got) != 0 {
		t.Fatalf("空文本应返回空：%v", got)
	}
}

// ---------- 输入校验 ----------

func TestValidateConsolidateInput(t *testing.T) {
	// 无消息
	reason := ValidateConsolidateInput(ConsolidateInput{})
	if reason == "" {
		t.Fatal("无消息应报错")
	}
	if !strings.Contains(reason, "no messages") {
		t.Fatalf("原因应说明：%q", reason)
	}

	// 有消息
	reason = ValidateConsolidateInput(ConsolidateInput{
		Messages: []map[string]any{{"role": "user", "content": "x"}},
	})
	if reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}
}

// ---------- 摘要条目构造 ----------

func TestBuildSummaryEntry(t *testing.T) {
	input := ConsolidateInput{
		TenantID:  1,
		UserID:    "u1",
		SessionID: "s1",
		TurnStart: 1,
		TurnEnd:   5,
	}

	entry, err := BuildSummaryEntry("sms_abc", input, "内容", []string{"a"}, map[string][]string{"k": {"v"}})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if entry.ID != "sms_abc" || entry.TenantID != 1 {
		t.Fatalf("字段不对：%+v", entry)
	}
	if entry.Content != "内容" {
		t.Fatalf("内容不对：%q", entry.Content)
	}
	// 内容哈希要自动算
	if !strings.HasPrefix(entry.ContentHash, "sha256:") {
		t.Fatalf("应自动算哈希：%q", entry.ContentHash)
	}
	if entry.Status != MemoryStatusActive {
		t.Fatalf("状态不对：%q", entry.Status)
	}
	if entry.TurnStart != 1 || entry.TurnEnd != 5 {
		t.Fatalf("轮次不对：%d-%d", entry.TurnStart, entry.TurnEnd)
	}
}

func TestBuildSummaryEntryEmptyContent(t *testing.T) {
	if _, err := BuildSummaryEntry("sms_abc", ConsolidateInput{}, "  ", nil, nil); err == nil {
		t.Fatal("空内容应报错")
	}
	if _, err := BuildSummaryEntry("", ConsolidateInput{}, "内容", nil, nil); err == nil {
		t.Fatal("空 ID 应报错")
	}
}

// nil 的 topics / entities 要变成空集合。
func TestBuildSummaryEntryNilCollections(t *testing.T) {
	entry, err := BuildSummaryEntry("sms_abc", ConsolidateInput{}, "内容", nil, nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if entry.Topics == nil || entry.Entities == nil {
		t.Fatalf("应为空集合而不是 nil：%+v", entry)
	}
}

// ---------- 端到端 ----------

// LLM 不可用时系统仍然能产出摘要——质量差一些，但记忆不会断。
func TestConsolidateFromMessages(t *testing.T) {
	input := ConsolidateInput{
		TenantID:  1,
		UserID:    "u1",
		SessionID: "s1",
		Messages: []map[string]any{
			{"role": "user", "content": "我们用 PostgreSQL，访问 https://example.com"},
			{"role": "assistant", "content": "好的，2026-12-09 开始"},
		},
	}

	entry, err := ConsolidateFromMessages(input)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if entry.ID == "" {
		t.Fatal("应生成 ID")
	}
	if !strings.Contains(entry.Content, "PostgreSQL") {
		t.Fatalf("摘要应含关键内容：%q", entry.Content)
	}
	// 实体与主题要自动提取
	if len(entry.Entities["urls"]) == 0 {
		t.Fatalf("应提取 URL：%v", entry.Entities)
	}
	if len(entry.Entities["dates"]) == 0 {
		t.Fatalf("应提取日期：%v", entry.Entities)
	}
}

func TestConsolidateFromMessagesNoContent(t *testing.T) {
	input := ConsolidateInput{
		Messages: []map[string]any{{"role": "user", "content": ""}},
	}

	if _, err := ConsolidateFromMessages(input); err == nil {
		t.Fatal("无内容应报错")
	}
}

// ---------- 结果字典 ----------

func TestConsolidateResultDict(t *testing.T) {
	result := ConsolidateResult{Skipped: true}

	dict := result.Dict()
	if dict["skipped"] != true {
		t.Fatalf("skipped 不对：%v", dict)
	}
	// 空字段输出 nil 而不是空串——前端据此区分「有」与「没有」
	if dict["error"] != nil {
		t.Fatalf("空 error 应为 nil：%v", dict["error"])
	}
	if dict["summary"] != nil {
		t.Fatalf("无摘要时应为 nil：%v", dict["summary"])
	}

	// 有错误时输出字符串
	result.Error = "出错了"
	if result.Dict()["error"] != "出错了" {
		t.Fatal("错误应输出")
	}

	// 有近重复 ID
	result.NearDuplicateOf = "sms_x"
	if result.Dict()["near_duplicate_of"] != "sms_x" {
		t.Fatal("近重复 ID 应输出")
	}
}

func TestConsolidateResultDictWithSummary(t *testing.T) {
	entry := &SummaryEntry{ID: "sms_1", Content: "内容"}
	result := ConsolidateResult{Summary: entry}

	dict := result.Dict()
	summary, ok := dict["summary"].(map[string]any)
	if !ok {
		t.Fatalf("摘要应是字典：%T", dict["summary"])
	}
	if summary["id"] != "sms_1" {
		t.Fatalf("摘要字段不对：%v", summary)
	}
}
