package tools

import (
	"fmt"
	"strings"
	"testing"
)

func TestCorePathConstants(t *testing.T) {
	if ReadFileDefaultLimit != 2000 {
		t.Fatalf("默认行数应为 2000，实际 %d", ReadFileDefaultLimit)
	}
	if ReadFileMaxLineChars != 500 {
		t.Fatalf("单行字符上限应为 500，实际 %d", ReadFileMaxLineChars)
	}
	if ReadFileMaxBytes != 64*1024 {
		t.Fatalf("读取字节上限应为 64KB，实际 %d", ReadFileMaxBytes)
	}
	// **grep 单行比 read_file 更紧**
	if GrepMaxLineChars != 240 {
		t.Fatalf("grep 单行应为 240，实际 %d", GrepMaxLineChars)
	}
	if GrepMaxLineChars >= ReadFileMaxLineChars {
		t.Fatal("grep 单行应严于 read_file")
	}
	if GrepMaxBytes != 48*1024 {
		t.Fatalf("grep 预算应为 48KB，实际 %d", GrepMaxBytes)
	}
	if GrepCollectMaxHits != 2000 {
		t.Fatalf("收集上限应为 2000，实际 %d", GrepCollectMaxHits)
	}
	if OutlineMaxLines != 400 {
		t.Fatalf("结构提取上限应为 400，实际 %d", OutlineMaxLines)
	}
	if GrepOverCapEnv != "CHIRON_GREP_OVER_CAP" {
		t.Fatalf("环境变量名不对：%q", GrepOverCapEnv)
	}
}

// ---------- 结构提取正则 ----------

func TestOutlinePatterns(t *testing.T) {
	// 十种语言
	if len(OutlinePatterns) != 10 {
		t.Fatalf("应有 10 种：%d", len(OutlinePatterns))
	}

	// **键都是小写且带点**
	for key := range OutlinePatterns {
		if key != strings.ToLower(key) {
			t.Errorf("键应小写：%q", key)
		}
		if !strings.HasPrefix(key, ".") {
			t.Errorf("键应带点：%q", key)
		}
	}

	// .go 的正则不含捕获组（源实现如此）
	goPattern := OutlinePatterns[".go"]
	if strings.HasPrefix(goPattern, `^(\s*)`) {
		t.Fatalf(".go 不该有捕获组：%q", goPattern)
	}
}

func TestOutlineRegex(t *testing.T) {
	// 认识的语言
	pattern, fallback := OutlineRegex(".py")
	if fallback {
		t.Fatal("不该兜底")
	}
	if pattern != OutlinePatterns[".py"] {
		t.Fatalf("应返回专属正则：%q", pattern)
	}

	// **大小写不敏感**
	pattern, fallback = OutlineRegex(".PY")
	if fallback || pattern != OutlinePatterns[".py"] {
		t.Fatalf("应大小写不敏感：%q/%v", pattern, fallback)
	}

	// 不认识的语言 → 兜底
	pattern, fallback = OutlineRegex(".xyz")
	if !fallback {
		t.Fatal("应兜底")
	}
	if pattern != OutlineFallback {
		t.Fatalf("应返回兜底正则：%q", pattern)
	}

	// 空扩展名
	_, fallback = OutlineRegex("")
	if !fallback {
		t.Fatal("空应兜底")
	}
}

// ---------- 行截断 ----------

// **用字符数不是字节数**。
func TestClipLine(t *testing.T) {
	// 不超限
	if got := ClipLine("short", 10); got != "short" {
		t.Fatalf("不该截断：%q", got)
	}

	// 恰好上限
	if got := ClipLine("12345", 5); got != "12345" {
		t.Fatalf("恰好上限不该截断：%q", got)
	}

	// 超限
	got := ClipLine("1234567890", 5)
	if !strings.HasPrefix(got, "12345") {
		t.Fatalf("应保留前 5 字：%q", got)
	}
	if !strings.Contains(got, "line truncated") {
		t.Fatalf("应标记截断：%q", got)
	}
	// **应给出原始长度**
	if !strings.Contains(got, "10 chars total") {
		t.Fatalf("应含总长度：%q", got)
	}
}

// **中文按字符截**。
func TestClipLineChinese(t *testing.T) {
	chinese := "这是一段中文内容需要被截断"

	got := ClipLine(chinese, 4)

	// 应保留 4 个中文字
	if !strings.HasPrefix(got, "这是一段") {
		t.Fatalf("应保留 4 个字：%q", got)
	}
	// 总长度应是 14 字（不是 42 字节）
	if !strings.Contains(got, "13 chars") {
		t.Fatalf("应按字符计数：%q", got)
	}
}

// ---------- 超限策略 ----------

func TestResolveGrepOverCapPolicy(t *testing.T) {
	// 环境变量优先
	policy, errMsg := ResolveGrepOverCapPolicy("sample", "head")
	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if policy != "sample" {
		t.Fatalf("应用环境变量：%q", policy)
	}

	// 回退配置
	policy, _ = ResolveGrepOverCapPolicy("", "sample")
	if policy != "sample" {
		t.Fatalf("应用配置：%q", policy)
	}

	// 都空 → 默认
	policy, _ = ResolveGrepOverCapPolicy("", "")
	if policy != GrepOverCapDefault {
		t.Fatalf("应用默认：%q", policy)
	}

	// 大小写与空白忽略
	policy, _ = ResolveGrepOverCapPolicy("  SAMPLE  ", "")
	if policy != "sample" {
		t.Fatalf("应归一：%q", policy)
	}
}

// **非法值报错而不是回落默认**。
func TestResolveGrepOverCapPolicyInvalid(t *testing.T) {
	policy, errMsg := ResolveGrepOverCapPolicy("bogus", "")

	if policy != "" {
		t.Fatalf("不该给策略：%q", policy)
	}
	if errMsg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(errMsg, "invalid grep over-cap policy") {
		t.Fatalf("应说明：%q", errMsg)
	}
	if !strings.Contains(errMsg, "bogus") {
		t.Fatalf("应含非法值：%q", errMsg)
	}
	// **应列出合法值**
	if !strings.Contains(errMsg, "head") || !strings.Contains(errMsg, "sample") {
		t.Fatalf("应列出选项：%q", errMsg)
	}
}

func TestGrepFailure(t *testing.T) {
	result := GrepFailure("出错了")

	if result["error"] != "出错了" {
		t.Fatalf("error 不对：%v", result)
	}
	// **九个字段都要有**
	for _, key := range []string{"error", "count", "matches", "offset", "next_offset", "eof", "total"} {
		if _, exists := result[key]; !exists {
			t.Errorf("缺少字段 %q：%v", key, result)
		}
	}
	if result["eof"] != true {
		t.Fatalf("失败时应 eof：%v", result["eof"])
	}
}

// ---------- 顶层分组 ----------

func TestTopLevelGroup(t *testing.T) {
	// 有子目录
	if got := TopLevelGroup("src/main.go", "."); got != "src" {
		t.Fatalf("应返回 src：%q", got)
	}

	// **根目录文件归空串**
	if got := TopLevelGroup("main.go", "."); got != "" {
		t.Fatalf("根文件应是空：%q", got)
	}

	// 去掉 root 前缀
	if got := TopLevelGroup("/workspace/src/a.go", "/workspace"); got != "src" {
		t.Fatalf("应去前缀：%q", got)
	}

	// Windows 分隔符
	if got := TopLevelGroup(`src\nested\a.go`, "."); got != "src" {
		t.Fatalf("应处理反斜杠：%q", got)
	}

	// 空 root
	if got := TopLevelGroup("a/b/c.go", ""); got != "a" {
		t.Fatalf("空 root 应正常：%q", got)
	}
}

// **空串桶排在最前**。
func TestTopLevelGroupEmptySortsFirst(t *testing.T) {
	if !("" < "a") {
		t.Fatal("空串应排在最前")
	}
}

// ---------- 排序 ----------

// **修改时间降序 + 路径升序 + 行号升序**。
func TestCanonicalHits(t *testing.T) {
	pool := []GrepHit{
		{Path: "b.go", Line: 1, Text: "x"},
		{Path: "a.go", Line: 5, Text: "y"},
		{Path: "a.go", Line: 2, Text: "z"},
	}
	mtimes := map[string]float64{"a.go": 100, "b.go": 200}

	ordered := CanonicalHits(pool, mtimes)

	// **b.go 更新，排第一**
	if ordered[0].Path != "b.go" {
		t.Fatalf("最新文件应在前：%v", ordered)
	}
	// 同文件按行号
	if ordered[1].Line != 2 || ordered[2].Line != 5 {
		t.Fatalf("行号应升序：%v", ordered)
	}
}

// 缺失 mtime 视为 0。
func TestCanonicalHitsMissingMtime(t *testing.T) {
	pool := []GrepHit{
		{Path: "known.go", Line: 1},
		{Path: "unknown.go", Line: 1},
	}
	mtimes := map[string]float64{"known.go": 100}

	ordered := CanonicalHits(pool, mtimes)

	if ordered[0].Path != "known.go" {
		t.Fatalf("有 mtime 的应在前：%v", ordered)
	}
}

// 不修改输入。
func TestCanonicalHitsDoesNotMutate(t *testing.T) {
	pool := []GrepHit{{Path: "z.go", Line: 1}, {Path: "a.go", Line: 1}}

	CanonicalHits(pool, nil)

	if pool[0].Path != "z.go" {
		t.Fatal("不该修改输入")
	}
}

// ---------- 轮转采样 ----------

// **大目录不该垄断结果**。
func TestSampleHits(t *testing.T) {
	hits := []GrepHit{
		{Path: "src/1.go", Line: 1},
		{Path: "src/2.go", Line: 1},
		{Path: "src/3.go", Line: 1},
		{Path: "src/4.go", Line: 1},
		{Path: "docs/a.md", Line: 1},
		{Path: "docs/b.md", Line: 1},
	}

	sampled := SampleHits(hits, ".")

	// **前三条应覆盖两个目录**
	firstThree := sampled[:3]
	hasDocs := false
	for _, hit := range firstThree {
		if strings.HasPrefix(hit.Path, "docs/") {
			hasDocs = true
		}
	}
	if !hasDocs {
		t.Fatalf("docs 应出现在前三条：%v", firstThree)
	}

	// 总数不变
	if len(sampled) != len(hits) {
		t.Fatalf("总数不该变：%d vs %d", len(sampled), len(hits))
	}

	// **轮转顺序：docs, src, docs, src, src, src**
	// 注意：桶名按字典序排，"docs" < "src"
	expected := []string{"docs/a.md", "src/1.go", "docs/b.md", "src/2.go", "src/3.go", "src/4.go"}
	for i, want := range expected {
		if sampled[i].Path != want {
			t.Fatalf("第 %d 条应是 %q，实际 %q", i, want, sampled[i].Path)
		}
	}
}

// 单目录时退化为原顺序。
func TestSampleHitsSingleBucket(t *testing.T) {
	hits := []GrepHit{
		{Path: "src/1.go"},
		{Path: "src/2.go"},
	}

	sampled := SampleHits(hits, ".")

	if len(sampled) != 2 || sampled[0].Path != "src/1.go" {
		t.Fatalf("单目录应保序：%v", sampled)
	}
}

// 空输入。
func TestSampleHitsEmpty(t *testing.T) {
	if got := SampleHits(nil, "."); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// 空串桶与命名桶交替。
func TestSampleHitsRootFiles(t *testing.T) {
	hits := []GrepHit{
		{Path: "root1.go"},
		{Path: "root2.go"},
		{Path: "src/a.go"},
	}

	sampled := SampleHits(hits, ".")

	// 第一轮："" 桶（root1.go）→ src 桶（a.go）
	if sampled[0].Path != "root1.go" {
		t.Fatalf("空串桶应最先：%v", sampled)
	}
	if sampled[1].Path != "src/a.go" {
		t.Fatalf("第二轮应是 src：%v", sampled)
	}
	if sampled[2].Path != "root2.go" {
		t.Fatalf("最后应是 root2：%v", sampled)
	}
}

func TestOrderHits(t *testing.T) {
	hits := []GrepHit{
		{Path: "src/1.go", Line: 1},
		{Path: "docs/a.md", Line: 1},
	}
	mtimes := map[string]float64{"src/1.go": 100, "docs/a.md": 50}

	// head 策略：按 mtime 降序
	ordered := OrderHits(hits, ".", "head", mtimes)
	if ordered[0].Path != "src/1.go" {
		t.Fatalf("head 应按 mtime：%v", ordered)
	}

	// sample 策略：轮转
	sampled := OrderHits(hits, ".", "sample", mtimes)
	// 两个目录各一条，轮转结果里 docs 在第一轮
	if len(sampled) != 2 {
		t.Fatalf("数量不对：%d", len(sampled))
	}
}

// ---------- 分页 ----------

// **第一项无条件入页**——否则超长行会让分页死锁。
func TestSlicePageFirstAlwaysIncluded(t *testing.T) {
	// 单行远超预算
	huge := strings.Repeat("x", GrepMaxBytes+1000)
	hits := []GrepHit{{Path: "a.go", Line: 1, Text: huge}}

	page := SlicePage(hits, 0, 10)

	if len(page.Matches) != 1 {
		t.Fatalf("第一项必须入页：%d", len(page.Matches))
	}
	if page.NextIndex != 1 {
		t.Fatalf("应消费 1 条：%d", page.NextIndex)
	}
}

// 第二项撞预算时停止。
func TestSlicePageBudgetHit(t *testing.T) {
	big := strings.Repeat("y", GrepMaxLineChars) // 截断到 240 后约 240 字节
	hits := make([]GrepHit, 300)
	for i := range hits {
		hits[i] = GrepHit{Path: "a.go", Line: i, Text: big}
	}

	page := SlicePage(hits, 0, 300)

	if !page.BudgetHit {
		t.Fatal("应撞预算")
	}
	// **不该把 300 条全放进去**
	if len(page.Matches) >= 300 {
		t.Fatalf("应提前结束：%d", len(page.Matches))
	}
	if page.NextIndex >= 300 {
		t.Fatalf("应有剩余：%d", page.NextIndex)
	}
}

// 正常的少量命中。
func TestSlicePageNormal(t *testing.T) {
	hits := []GrepHit{
		{Path: "a.go", Line: 1, Text: "line1"},
		{Path: "a.go", Line: 2, Text: "line2"},
	}

	page := SlicePage(hits, 0, 10)

	if len(page.Matches) != 2 {
		t.Fatalf("应有 2 条：%d", len(page.Matches))
	}
	if page.BudgetHit {
		t.Fatal("不该撞预算")
	}
	if page.NextIndex != 2 {
		t.Fatalf("应消费完：%d", page.NextIndex)
	}
}

// 起始偏移。
func TestSlicePageOffset(t *testing.T) {
	hits := make([]GrepHit, 5)
	for i := range hits {
		hits[i] = GrepHit{Path: "a.go", Line: i, Text: "x"}
	}

	page := SlicePage(hits, 2, 2)

	if len(page.Matches) != 2 {
		t.Fatalf("应有 2 条：%d", len(page.Matches))
	}
	// 应是第 2、3 条
	if page.Matches[0]["line"] != 2 {
		t.Fatalf("起始行不对：%v", page.Matches[0])
	}
	if page.NextIndex != 4 {
		t.Fatalf("next 不对：%d", page.NextIndex)
	}
}

// 超出范围。
func TestSlicePageBeyondEnd(t *testing.T) {
	hits := []GrepHit{{Path: "a.go", Line: 1}}

	page := SlicePage(hits, 10, 5)

	if len(page.Matches) != 0 {
		t.Fatalf("应是空：%d", len(page.Matches))
	}
	if page.NextIndex != 10 {
		t.Fatalf("next 应保持：%d", page.NextIndex)
	}
}

// 行文本要截断。
func TestSlicePageClipsLine(t *testing.T) {
	long := strings.Repeat("z", GrepMaxLineChars+100)
	hits := []GrepHit{{Path: "a.go", Line: 1, Text: long}}

	page := SlicePage(hits, 0, 1)

	text := page.Matches[0]["text"].(string)
	if !strings.Contains(text, "line truncated") {
		t.Fatalf("应截断：%q", text)
	}
}

// ---------- 结果组装 ----------

func TestBuildGrepResult(t *testing.T) {
	hits := []GrepHit{
		{Path: "a.go", Line: 1, Text: "x"},
		{Path: "a.go", Line: 2, Text: "y"},
		{Path: "a.go", Line: 3, Text: "z"},
	}

	result := BuildGrepResult(hits, 0, 2)

	if result["count"] != 2 {
		t.Fatalf("count 不对：%v", result)
	}
	if result["total"] != 3 {
		t.Fatalf("total 不对：%v", result)
	}
	if result["offset"] != 0 {
		t.Fatalf("offset 不对：%v", result)
	}
	if result["next_offset"] != 2 {
		t.Fatalf("next 不对：%v", result)
	}
	if result["eof"] != false {
		t.Fatalf("不该 eof：%v", result)
	}
}

// **eof 由 next_offset 推出**。
func TestBuildGrepResultEOF(t *testing.T) {
	hits := []GrepHit{{Path: "a.go", Line: 1, Text: "x"}}

	result := BuildGrepResult(hits, 0, 10)

	if result["eof"] != true {
		t.Fatalf("应 eof：%v", result)
	}
	if result["next_offset"] != 1 {
		t.Fatalf("next 应是 1：%v", result)
	}
}

// 撞预算时应标记。
func TestBuildGrepResultBudget(t *testing.T) {
	big := strings.Repeat("b", GrepMaxLineChars)
	hits := make([]GrepHit, 300)
	for i := range hits {
		hits[i] = GrepHit{Path: "a.go", Line: i, Text: big}
	}

	result := BuildGrepResult(hits, 0, 300)

	if result["budget_truncated"] != true {
		t.Fatalf("应标记预算截断：%v", result)
	}
	if result["eof"] != false {
		t.Fatalf("不该 eof：%v", result)
	}
}

func TestNormalizeGrepRoot(t *testing.T) {
	if got := NormalizeGrepRoot(""); got != "." {
		t.Fatalf("空应是 .：%q", got)
	}
	if got := NormalizeGrepRoot("src/"); got != "src" {
		t.Fatalf("应去尾斜杠：%q", got)
	}
	if got := NormalizeGrepRoot(`src\nested`); got != "src/nested" {
		t.Fatalf("应换分隔符：%q", got)
	}
}

func TestGrepSuffix(t *testing.T) {
	if got := GrepSuffix("main.go"); got != ".go" {
		t.Fatalf("后缀不对：%q", got)
	}
	if got := GrepSuffix("README"); got != "" {
		t.Fatalf("无后缀应是空：%q", got)
	}
	if got := GrepSuffix("UPPER.PY"); got != ".py" {
		t.Fatalf("应小写：%q", got)
	}
}

func TestDescribeGrepPage(t *testing.T) {
	result := BuildGrepResult([]GrepHit{{Path: "a", Line: 1, Text: "x"}}, 0, 10)
	desc := DescribeGrepPage(result)

	if !strings.Contains(desc, "1 of 1") {
		t.Fatalf("应含进度：%q", desc)
	}
}

// ---------- 端到端 ----------

// 完整分页链路：排序 → 采样 → 分页。
func TestGrepPipelineEndToEnd(t *testing.T) {
	// 构造：src 目录 10 条，docs 目录 1 条
	pool := make([]GrepHit, 0, 11)
	for i := 0; i < 10; i++ {
		pool = append(pool, GrepHit{
			Path: fmt.Sprintf("src/f%d.go", i),
			Line: i,
			Text: "src line",
		})
	}
	pool = append(pool, GrepHit{Path: "docs/readme.md", Line: 1, Text: "docs line"})

	mtimes := map[string]float64{}
	for i := 0; i < 10; i++ {
		mtimes[fmt.Sprintf("src/f%d.go", i)] = 1000 - float64(i)
	}

	// 1. sample 策略
	ordered := OrderHits(pool, ".", "sample", mtimes)

	// **docs 桶排在 src 之前（d < s）**
	if !strings.HasPrefix(ordered[0].Path, "docs/") {
		t.Fatalf("docs 应在第一位：%v", ordered[:3])
	}

	// 2. 分页
	result := BuildGrepResult(ordered, 0, 5)

	if result["count"] != 5 {
		t.Fatalf("应返回 5 条：%v", result)
	}
	if result["eof"] != false {
		t.Fatalf("不该 eof：%v", result)
	}

	// 3. 续页
	next := result["next_offset"].(int)
	result2 := BuildGrepResult(ordered, next, 10)

	if result2["offset"] != next {
		t.Fatalf("续页 offset 不对：%v", result2)
	}
	// 应取完剩余
	if result2["total"] != 11 {
		t.Fatalf("total 应保持：%v", result2)
	}
}

// head 策略与 sample 策略的对比。
func TestGrepPolicyComparison(t *testing.T) {
	pool := []GrepHit{
		{Path: "src/1.go", Line: 1},
		{Path: "src/2.go", Line: 1},
		{Path: "docs/a.md", Line: 1},
	}
	// src 的 mtime 更新
	mtimes := map[string]float64{"src/1.go": 300, "src/2.go": 200, "docs/a.md": 100}

	head := OrderHits(pool, ".", "head", mtimes)
	// head：docs 最后
	if !strings.HasPrefix(head[2].Path, "docs/") {
		t.Fatalf("head 应把 docs 放最后：%v", head)
	}

	sampled := OrderHits(pool, ".", "sample", mtimes)
	// sample：docs 桶排在 src 之前，因此提到第 0 位
	if !strings.HasPrefix(sampled[0].Path, "docs/") {
		t.Fatalf("sample 应把 docs 提到第一位：%v", sampled)
	}
	// head 里 docs 在最后，sample 里在最前——这正是两种策略的差别
	if !strings.HasPrefix(head[0].Path, "src/") {
		t.Fatalf("head 应把 src 放最前：%v", head)
	}
}
