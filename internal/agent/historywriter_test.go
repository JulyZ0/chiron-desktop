package agent

import (
	"strings"
	"testing"
)

func TestHistoryWriterConstants(t *testing.T) {
	if MessageContentMaxChars != 256_000 {
		t.Fatalf("内容上限不对：%d", MessageContentMaxChars)
	}
	if ArchiveThresholdBytes != 4*1024*1024 {
		t.Fatalf("归档阈值不对：%d", ArchiveThresholdBytes)
	}
	if ArchiveInlineChars != 64_000 {
		t.Fatalf("内联字符数不对：%d", ArchiveInlineChars)
	}
	if DefaultHistoryLimit != 500 {
		t.Fatalf("默认条数不对：%d", DefaultHistoryLimit)
	}
	if ArchiveRefPrefix != "arc_" {
		t.Fatalf("前缀不对：%q", ArchiveRefPrefix)
	}
	if ArchiveRefDigestChars != 12 {
		t.Fatalf("随机部分不对：%d", ArchiveRefDigestChars)
	}
}

// ---------- 摘要格式 ----------

// **64 位小写十六进制**。
func TestIsValidSourceDigest(t *testing.T) {
	valid := strings.Repeat("a", 64)
	if !IsValidSourceDigest(valid) {
		t.Fatal("应合法")
	}
	// 混合数字
	if !IsValidSourceDigest(strings.Repeat("0123456789abcdef", 4)) {
		t.Fatal("应合法")
	}

	invalid := []string{
		"",
		strings.Repeat("a", 63),        // 太短
		strings.Repeat("a", 65),        // 太长
		strings.Repeat("A", 64),        // **大写不合法**
		strings.Repeat("g", 64),        // 非十六进制
		strings.Repeat("a", 64) + "\n", // 尾部换行
	}
	for _, digest := range invalid {
		if IsValidSourceDigest(digest) {
			t.Errorf("%q 不该合法", digest)
		}
	}
}

// ---------- 内容截断 ----------

// **按字符截断**。
func TestTruncateMessageContent(t *testing.T) {
	// 短文本原样
	if got := TruncateMessageContent("短", 100); got != "短" {
		t.Fatalf("不该改：%q", got)
	}
	// 恰好上限
	exact := strings.Repeat("a", 100)
	if got := TruncateMessageContent(exact, 100); got != exact {
		t.Fatalf("恰好不该改：%q", got)
	}

	// **超限截断 + 说明**
	long := strings.Repeat("a", 150)
	got := TruncateMessageContent(long, 100)
	if !strings.HasPrefix(got, strings.Repeat("a", 100)) {
		t.Fatalf("应保留前 100：%q", got[:20])
	}
	if !strings.Contains(got, "truncated at 100 chars") {
		t.Fatalf("应含说明：%q", got)
	}
	if !strings.Contains(got, "original 150") {
		t.Fatalf("应含原始长度：%q", got)
	}
}

// **按字符而不是字节**。
func TestTruncateMessageContentRunes(t *testing.T) {
	// 200 个中文字 = 200 字符 = 600 字节
	chinese := strings.Repeat("中", 200)

	got := TruncateMessageContent(chinese, 100)

	// **应保留 100 个字符**
	body := strings.SplitN(got, "\n[...", 2)[0]
	if len([]rune(body)) != 100 {
		t.Fatalf("应保留 100 字符：%d", len([]rune(body)))
	}
	if !strings.Contains(got, "original 200") {
		t.Fatalf("应按字符计数：%q", got)
	}
}

// limit <= 0 用默认。
func TestTruncateMessageContentDefaultLimit(t *testing.T) {
	got := TruncateMessageContent("短文本", 0)
	if got != "短文本" {
		t.Fatalf("不该改：%q", got)
	}
}

// ---------- SQL 行数 ----------

// **与 subagent 里的同一份逻辑**。
func TestParseHistoryRowCount(t *testing.T) {
	cases := map[string]int{
		"UPDATE 3":     3,
		"DELETE 3":     3,
		"INSERT 0 1":   1,
		"INSERT 999 7": 7,
		"":             0,
		"SELECT 1":     0,
		"UPDATE":       0,
		"INSERT 1":     0,
		"UPDATE abc":   0,
		"BEGIN":        0,
	}
	for raw, want := range cases {
		if got := ParseHistoryRowCount(raw); got != want {
			t.Errorf("%q 应得 %d：%d", raw, want, got)
		}
	}
}

// ---------- 租户归一 ----------

// **bool 必须优先排掉**。
func TestCoerceTenantIDBool(t *testing.T) {
	// Python 里 isinstance(True, int) 为真，所以源实现先排 bool
	if got := CoerceTenantID(true); got != 0 {
		t.Fatalf("true 应是 0：%d", got)
	}
	if got := CoerceTenantID(false); got != 0 {
		t.Fatalf("false 应是 0：%d", got)
	}
}

func TestCoerceTenantID(t *testing.T) {
	cases := map[any]int64{
		0:        0,
		1:        1,
		42:       42,
		-5:       0, // **负数 → 0**
		int64(7): 7,
		"9":      9,
		"  11  ": 11,
		"0":      0,
		"-3":     0,
		"abc":    0,
		"":       0,
		nil:      0,
		1.9:      1, // 浮点截断
		0.5:      0, // **截断后 0**
		"12.7":   0, // **字符串浮点不解析**
	}
	for input, want := range cases {
		if got := CoerceTenantID(input); got != want {
			t.Errorf("%v 应得 %d：%d", input, want, got)
		}
	}
}

// ---------- fold 解码 ----------

// **lineage 必须是对象**。
func TestDecodeHistoryFoldRows(t *testing.T) {
	rows := []HistoryFoldRow{
		{
			CoveredFrom: 1, CoveredTo: 10,
			Digest: "abc", DigestModel: "gpt-4",
			BodySuffix: 3,
			Lineage:    map[string]any{"parent": "x"},
		},
	}

	folds := DecodeHistoryFoldRows(rows)

	if len(folds) != 1 {
		t.Fatalf("应有 1 条：%d", len(folds))
	}
	fold := folds[0]
	if fold.CoveredFrom != 1 || fold.CoveredTo != 10 {
		t.Fatalf("范围不对：%+v", fold)
	}
	if fold.Digest != "abc" || fold.DigestModel != "gpt-4" {
		t.Fatalf("摘要不对：%+v", fold)
	}
	if fold.BodySuffix != 3 {
		t.Fatalf("后缀不对：%d", fold.BodySuffix)
	}
	if fold.Lineage == nil || fold.Lineage["parent"] != "x" {
		t.Fatalf("谱系不对：%v", fold.Lineage)
	}
}

// **lineage 是字符串 → 当 JSON 解析**。
func TestDecodeHistoryFoldRowsStringLineage(t *testing.T) {
	rows := []HistoryFoldRow{
		{Lineage: `{"parent":"y","depth":2}`},
		{Lineage: `not json`},        // **解析失败 → nil**
		{Lineage: `[1,2,3]`},         // **数组 → nil**
		{Lineage: `"just a string"`}, // **字符串 → nil**
		{Lineage: ``},                // 空串 → nil
		{Lineage: nil},               // nil
		{Lineage: 42},                // 数字 → nil
	}

	folds := DecodeHistoryFoldRows(rows)

	if len(folds) != 7 {
		t.Fatalf("应有 7 条：%d", len(folds))
	}
	// 只有第一条有谱系
	if folds[0].Lineage == nil || folds[0].Lineage["parent"] != "y" {
		t.Fatalf("第一条应有谱系：%v", folds[0].Lineage)
	}
	for index := 1; index < len(folds); index++ {
		if folds[index].Lineage != nil {
			t.Errorf("第 %d 条不该有谱系：%v", index, folds[index].Lineage)
		}
	}
}

// 空输入。
func TestDecodeHistoryFoldRowsEmpty(t *testing.T) {
	if got := DecodeHistoryFoldRows(nil); got != nil {
		t.Fatalf("应是 nil：%v", got)
	}
}

func TestHistoryFoldDict(t *testing.T) {
	fold := HistoryFold{CoveredFrom: 1, CoveredTo: 2, Digest: "d"}

	dict := fold.Dict()

	// **六个键**
	if len(dict) != 6 {
		t.Fatalf("应有 6 个键：%d", len(dict))
	}
	// **无谱系时是 nil**
	if dict["lineage"] != nil {
		t.Fatalf("应是 nil：%v", dict["lineage"])
	}

	withLineage := HistoryFold{Lineage: map[string]any{"a": 1}}.Dict()
	if withLineage["lineage"] == nil {
		t.Fatal("应有谱系")
	}
}

// ---------- tool_calls 归一 ----------

// **三种分支**。
func TestNormalizeStoredToolCalls(t *testing.T) {
	calls := []any{
		// 1. **字符串 → 只有 id**
		"call-1",
		// 空字符串跳过
		"",
		// 2. **对象无 id → 跳过**
		map[string]any{"name": "no-id"},
		// 3. function 子对象形式
		map[string]any{
			"id": "call-2",
			"function": map[string]any{
				"name":      "read_file",
				"arguments": `{"path":"a.go"}`,
			},
		},
		// 4. 顶层字段形式
		map[string]any{
			"id":        "call-3",
			"name":      "write_file",
			"arguments": `{"path":"b.go"}`,
		},
		// 数字跳过
		42,
	}

	out := NormalizeStoredToolCalls(calls)

	if len(out) != 3 {
		t.Fatalf("应有 3 条：%v", out)
	}

	// 字符串形式：名字与参数空
	if out[0].ID != "call-1" || out[0].Name != "" || out[0].Arguments != "" {
		t.Fatalf("字符串形式不对：%+v", out[0])
	}

	// function 子对象
	if out[1].ID != "call-2" || out[1].Name != "read_file" {
		t.Fatalf("function 形式不对：%+v", out[1])
	}
	if out[1].Arguments != `{"path":"a.go"}` {
		t.Fatalf("参数不对：%q", out[1].Arguments)
	}

	// 顶层字段
	if out[2].ID != "call-3" || out[2].Name != "write_file" {
		t.Fatalf("顶层形式不对：%+v", out[2])
	}
}

// 空输入。
func TestNormalizeStoredToolCallsEmpty(t *testing.T) {
	if got := NormalizeStoredToolCalls(nil); got != nil {
		t.Fatalf("应是 nil：%v", got)
	}
}

func TestHistoryToolCallDict(t *testing.T) {
	dict := HistoryToolCall{ID: "c", Name: "n", Arguments: "a"}.Dict()

	if len(dict) != 3 {
		t.Fatalf("应有 3 个键：%d", len(dict))
	}
	if dict["id"] != "c" {
		t.Fatalf("id 不对：%v", dict["id"])
	}
}

// ---------- 消息行解码 ----------

// **关键的反转**。
func TestDecodeHistoryMessageRowsReverses(t *testing.T) {
	// SQL 用 ORDER BY seq DESC，所以行是倒序的
	rows := []HistoryMessageRow{
		{Role: "assistant", Content: "第三", HasSeq: true, Seq: 3},
		{Role: "user", Content: "第二", HasSeq: true, Seq: 2},
		{Role: "user", Content: "第一", HasSeq: true, Seq: 1},
	}

	messages := DecodeHistoryMessageRows(rows)

	if len(messages) != 3 {
		t.Fatalf("应有 3 条：%d", len(messages))
	}
	// **反转成时间顺序**
	if messages[0].Content != "第一" {
		t.Fatalf("第一条应是「第一」：%q", messages[0].Content)
	}
	if messages[2].Content != "第三" {
		t.Fatalf("最后应是「第三」：%q", messages[2].Content)
	}
}

// **seq=0 要保留**。
func TestDecodeHistoryMessageRowsSeqZero(t *testing.T) {
	rows := []HistoryMessageRow{
		{Role: "user", Content: "x", HasSeq: true, Seq: 0},
	}

	messages := DecodeHistoryMessageRows(rows)

	if !messages[0].HasSeq {
		t.Fatal("seq=0 应保留")
	}
	if messages[0].Seq != 0 {
		t.Fatalf("seq 应是 0：%d", messages[0].Seq)
	}
	// **Dict 里应出现 seq**
	if _, exists := messages[0].Dict()["seq"]; !exists {
		t.Fatal("Dict 应含 seq")
	}
}

// 无 seq。
func TestDecodeHistoryMessageRowsNoSeq(t *testing.T) {
	rows := []HistoryMessageRow{{Role: "user", Content: "x", HasSeq: false}}

	messages := DecodeHistoryMessageRows(rows)

	if messages[0].HasSeq {
		t.Fatal("不该有 seq")
	}
	if _, exists := messages[0].Dict()["seq"]; exists {
		t.Fatal("Dict 不该含 seq")
	}
}

// tool_calls 解析。
func TestDecodeHistoryMessageRowsToolCalls(t *testing.T) {
	rows := []HistoryMessageRow{
		{
			Role:      "assistant",
			Content:   "",
			ToolCalls: `[{"id":"c1","function":{"name":"f","arguments":"{}"}}]`,
		},
		// **非法 JSON → 无 tool_calls**
		{Role: "assistant", Content: "x", ToolCalls: "not json"},
		// **空数组 → 无 tool_calls**
		{Role: "assistant", Content: "y", ToolCalls: "[]"},
		// **空串 → 无 tool_calls**
		{Role: "assistant", Content: "z", ToolCalls: ""},
	}

	messages := DecodeHistoryMessageRows(rows)

	// 反转后第一条是空串那条
	if len(messages[0].ToolCalls) != 0 {
		t.Fatalf("空串不该有调用：%v", messages[0].ToolCalls)
	}
	if len(messages[1].ToolCalls) != 0 {
		t.Fatalf("空数组不该有调用：%v", messages[1].ToolCalls)
	}
	if len(messages[2].ToolCalls) != 0 {
		t.Fatalf("非法 JSON 不该有调用：%v", messages[2].ToolCalls)
	}
	// **最后一条（原第一条）有调用**
	if len(messages[3].ToolCalls) != 1 {
		t.Fatalf("应有 1 个调用：%v", messages[3].ToolCalls)
	}
	if messages[3].ToolCalls[0].Name != "f" {
		t.Fatalf("名字不对：%+v", messages[3].ToolCalls[0])
	}
}

// **Dict 只写存在的字段**。
func TestHistoryMessageDictOmitsMissing(t *testing.T) {
	// 最小消息
	message := HistoryMessage{Role: "user", Content: "hi"}
	dict := message.Dict()

	// **只有 role 与 content**
	if len(dict) != 2 {
		t.Fatalf("应只有 2 个键：%v", dict)
	}

	// 完整消息
	full := HistoryMessage{
		Role: "assistant", Content: "x", ID: "m1",
		HasSeq: true, Seq: 5,
		ToolCalls:  []HistoryToolCall{{ID: "c1"}},
		TurnID:     "t1",
		ToolCallID: "tc1",
	}.Dict()

	for _, key := range []string{"id", "seq", "tool_calls", "turn_id", "tool_call_id"} {
		if _, exists := full[key]; !exists {
			t.Errorf("应含 %q", key)
		}
	}
	if len(full) != 7 {
		t.Fatalf("应有 7 个键：%d", len(full))
	}
}

// ---------- 回填 ----------

// **只填空值**。
func TestBackfillToolCallNames(t *testing.T) {
	messages := []HistoryMessage{
		{
			Role: "assistant",
			ToolCalls: []HistoryToolCall{
				{ID: "c1"},                    // 名字与参数都空 → 全填
				{ID: "c2", Name: "已有名字"},      // 名字保留
				{ID: "c3", Arguments: "已有参数"}, // 参数保留
			},
		},
	}
	meta := map[string]HistoryToolCall{
		"c1": {ID: "c1", Name: "meta-name-1", Arguments: "meta-args-1"},
		"c2": {ID: "c2", Name: "meta-name-2", Arguments: "meta-args-2"},
		"c3": {ID: "c3", Name: "meta-name-3", Arguments: "meta-args-3"},
	}

	filled := BackfillToolCallNames(messages, meta)

	// c1 填两个，c2 填一个参数，c3 填一个名字 = 4
	if filled != 4 {
		t.Fatalf("应填 4 处：%d", filled)
	}
	if messages[0].ToolCalls[0].Name != "meta-name-1" {
		t.Fatalf("c1 名字应填：%q", messages[0].ToolCalls[0].Name)
	}
	// **c2 的名字不该被覆盖**
	if messages[0].ToolCalls[1].Name != "已有名字" {
		t.Fatalf("c2 名字不该覆盖：%q", messages[0].ToolCalls[1].Name)
	}
	if messages[0].ToolCalls[1].Arguments != "meta-args-2" {
		t.Fatalf("c2 参数应填：%q", messages[0].ToolCalls[1].Arguments)
	}
	// **c3 的参数不该被覆盖**
	if messages[0].ToolCalls[2].Arguments != "已有参数" {
		t.Fatalf("c3 参数不该覆盖：%q", messages[0].ToolCalls[2].Arguments)
	}
}

// 元数据里没有的 id 跳过。
func TestBackfillToolCallNamesUnknownID(t *testing.T) {
	messages := []HistoryMessage{
		{Role: "assistant", ToolCalls: []HistoryToolCall{{ID: "unknown"}}},
	}

	filled := BackfillToolCallNames(messages, map[string]HistoryToolCall{
		"other": {Name: "x"},
	})

	if filled != 0 {
		t.Fatalf("应填 0：%d", filled)
	}
	if messages[0].ToolCalls[0].Name != "" {
		t.Fatalf("不该填：%q", messages[0].ToolCalls[0].Name)
	}
}

// 空输入。
func TestBackfillToolCallNamesEmpty(t *testing.T) {
	if got := BackfillToolCallNames(nil, map[string]HistoryToolCall{"a": {}}); got != 0 {
		t.Fatalf("应得 0：%d", got)
	}
	if got := BackfillToolCallNames(
		[]HistoryMessage{{Role: "x"}}, nil); got != 0 {
		t.Fatalf("应得 0：%d", got)
	}
}

// **收集 id 时去重**。
func TestCollectToolCallIDs(t *testing.T) {
	messages := []HistoryMessage{
		{ToolCalls: []HistoryToolCall{{ID: "c1"}, {ID: "c2"}}},
		{ToolCalls: []HistoryToolCall{{ID: "c2"}, {ID: "c3"}}}, // c2 重复
		{ToolCalls: []HistoryToolCall{{ID: ""}}},               // 空 id 跳过
	}

	ids := CollectToolCallIDs(messages)

	if len(ids) != 3 {
		t.Fatalf("应有 3 个（去重）：%v", ids)
	}
	if ids[0] != "c1" || ids[1] != "c2" || ids[2] != "c3" {
		t.Fatalf("顺序不对：%v", ids)
	}

	// 空输入
	if got := CollectToolCallIDs(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 序列化 ----------

func TestToolCallsJSON(t *testing.T) {
	// **无调用 → 空串**
	if got := ToolCallsJSON(nil); got != "" {
		t.Fatalf("应是空串：%q", got)
	}

	// 有调用
	encoded := ToolCallsJSON([]HistoryToolCall{
		{ID: "c1", Name: "f", Arguments: "{}"},
	})
	if !strings.Contains(encoded, `"c1"`) {
		t.Fatalf("应含 id：%q", encoded)
	}
	if !strings.Contains(encoded, `"name":"f"`) {
		t.Fatalf("应含名字：%q", encoded)
	}
	// **中文不转义**
	encoded = ToolCallsJSON([]HistoryToolCall{{ID: "中文"}})
	if !strings.Contains(encoded, "中文") {
		t.Fatalf("不该转义中文：%q", encoded)
	}
}

// ---------- 归档 ----------

// **arc_ + 12 位十六进制**。
func TestBuildArchiveRef(t *testing.T) {
	// 全零
	ref := BuildArchiveRef(func() [16]byte { return [16]byte{} })
	if ref != "arc_000000000000" {
		t.Fatalf("格式不对：%q", ref)
	}
	if len(ref) != len(ArchiveRefPrefix)+ArchiveRefDigestChars {
		t.Fatalf("长度不对：%d", len(ref))
	}

	// 全 ff
	ref = BuildArchiveRef(func() [16]byte {
		var raw [16]byte
		for index := range raw {
			raw[index] = 0xff
		}
		return raw
	})
	if ref != "arc_ffffffffffff" {
		t.Fatalf("格式不对：%q", ref)
	}

	// nil 安全
	ref = BuildArchiveRef(nil)
	if !strings.HasPrefix(ref, ArchiveRefPrefix) {
		t.Fatalf("应有前缀：%q", ref)
	}
}

func TestArchivePath(t *testing.T) {
	got := ArchivePath("arc_abc")

	if got != "archives/arc_abc.txt" {
		t.Fatalf("路径不对：%q", got)
	}
}

// **达到 4 MiB 才归档**。
func TestShouldArchiveContent(t *testing.T) {
	if ShouldArchiveContent("短") {
		t.Fatal("小内容不该归档")
	}

	// 恰好 4 MiB
	exact := strings.Repeat("a", ArchiveThresholdBytes)
	if !ShouldArchiveContent(exact) {
		t.Fatal("恰好阈值应归档")
	}

	// 差一字节
	almost := strings.Repeat("a", ArchiveThresholdBytes-1)
	if ShouldArchiveContent(almost) {
		t.Fatal("不该归档")
	}
}

// ---------- 门控 ----------

// **四道**。
func TestShouldPersistHistory(t *testing.T) {
	if !ShouldPersistHistory("s1", 1, 1, false) {
		t.Fatal("应通过")
	}

	for _, testCase := range []struct {
		sessionID    string
		tenantID     int64
		messageCount int
		noRetention  bool
	}{
		{"", 1, 1, false},
		{"  ", 1, 1, false},
		{"s1", 0, 1, false},
		{"s1", -1, 1, false},
		{"s1", 1, 0, false},
		{"s1", 1, -1, false},
		// **no-retention 必须拦**
		{"s1", 1, 1, true},
	} {
		if ShouldPersistHistory(testCase.sessionID, testCase.tenantID,
			testCase.messageCount, testCase.noRetention) {
			t.Errorf("%+v 应被拦", testCase)
		}
	}
}

// **跳过 system**。
func TestSelectPersistableMessages(t *testing.T) {
	messages := []HistoryMessage{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: "问题"},
		{Role: "assistant", Content: "回答"},
		{Role: "tool", Content: "结果"},
	}

	// 无角色过滤
	selected := SelectPersistableMessages(messages, nil)
	if len(selected) != 3 {
		t.Fatalf("应跳过 system：%d", len(selected))
	}
	for _, message := range selected {
		if message.Role == "system" {
			t.Fatal("不该含 system")
		}
	}

	// **有角色过滤**
	selected = SelectPersistableMessages(messages,
		map[string]struct{}{"user": {}, "assistant": {}})
	if len(selected) != 2 {
		t.Fatalf("应有 2 条：%d", len(selected))
	}

	// 空输入
	if got := SelectPersistableMessages(nil, nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 投影声明 ----------

// **五道，格式先于比较**。
func TestShouldClaimProjection(t *testing.T) {
	digest := strings.Repeat("a", 64)

	// 通过
	if !ShouldClaimProjection("s1", 1, 1, digest, digest) {
		t.Fatal("应通过")
	}

	// session 空
	if ShouldClaimProjection("", 1, 1, digest, digest) {
		t.Fatal("session 空应拦")
	}
	// 租户
	if ShouldClaimProjection("s1", 0, 1, digest, digest) {
		t.Fatal("租户 0 应拦")
	}
	// messages 空
	if ShouldClaimProjection("s1", 1, 0, digest, digest) {
		t.Fatal("messages 空应拦")
	}
	// **摘要格式不对**
	if ShouldClaimProjection("s1", 1, 1, "short", "short") {
		t.Fatal("格式不对应拦")
	}
	// **格式对但不匹配**
	other := strings.Repeat("b", 64)
	if ShouldClaimProjection("s1", 1, 1, digest, other) {
		t.Fatal("不匹配应拦")
	}
}

// **格式先于匹配**。
func TestShouldClaimProjectionFormatFirst(t *testing.T) {
	// 两边都是非法格式但「相等」
	if ShouldClaimProjection("s1", 1, 1, "same", "same") {
		t.Fatal("格式非法时不该通过")
	}
}

func TestDescribeProjectionClaim(t *testing.T) {
	claim := ProjectionClaim{
		SessionID:       "s1",
		SourceDigest:    strings.Repeat("a", 64),
		MessageRevision: 7,
		Folds:           []HistoryFold{{}, {}},
	}

	desc := DescribeProjectionClaim(claim)

	// **摘要截到 12 位**
	if !strings.Contains(desc, strings.Repeat("a", 12)) {
		t.Fatalf("应含截断摘要：%q", desc)
	}
	if strings.Contains(desc, strings.Repeat("a", 13)) {
		t.Fatalf("不该含更长的摘要：%q", desc)
	}
	if !strings.Contains(desc, "rev=7") {
		t.Fatalf("应含版本：%q", desc)
	}
	if !strings.Contains(desc, "folds=2") {
		t.Fatalf("应含折叠数：%q", desc)
	}

	// 空摘要
	desc = DescribeProjectionClaim(ProjectionClaim{SessionID: "s"})
	if !strings.Contains(desc, "digest=-") {
		t.Fatalf("应给占位：%q", desc)
	}
}

func TestDescribeHistoryLoad(t *testing.T) {
	desc := DescribeHistoryLoad(
		[]HistoryMessage{
			{Role: "user"},
			{Role: "assistant", ToolCalls: []HistoryToolCall{{ID: "a"}, {ID: "b"}}},
		},
		[]HistoryFold{{}, {}, {}},
	)

	for _, expected := range []string{"2 message", "2 tool call", "3 fold"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 消息行 → 反转 → 归一 → 回填 的完整链路。
func TestHistoryWriterEndToEnd(t *testing.T) {
	// SQL 结果：倒序，最近的在前面
	rows := []HistoryMessageRow{
		{
			Role: "tool", Content: "文件内容", ToolCallID: "tc-1",
			HasSeq: true, Seq: 3,
		},
		{
			Role:      "assistant",
			ToolCalls: `[{"id":"tc-1"}]`, // 只有 id，名字待回填
			HasSeq:    true, Seq: 2,
		},
		{Role: "user", Content: "读一下文件", HasSeq: true, Seq: 1},
	}

	// 1. **解码并反转**
	messages := DecodeHistoryMessageRows(rows)
	if len(messages) != 3 {
		t.Fatalf("应有 3 条：%d", len(messages))
	}
	if messages[0].Role != "user" {
		t.Fatalf("第一条应是 user：%q", messages[0].Role)
	}
	if messages[2].Role != "tool" {
		t.Fatalf("最后应是 tool：%q", messages[2].Role)
	}

	// 2. 收集 id
	ids := CollectToolCallIDs(messages)
	if len(ids) != 1 || ids[0] != "tc-1" {
		t.Fatalf("id 不对：%v", ids)
	}

	// 3. **回填名字**
	filled := BackfillToolCallNames(messages, map[string]HistoryToolCall{
		"tc-1": {ID: "tc-1", Name: "read_file", Arguments: `{"path":"a.go"}`},
	})
	if filled != 2 {
		t.Fatalf("应填 2 处（名与参数）：%d", filled)
	}
	if messages[1].ToolCalls[0].Name != "read_file" {
		t.Fatalf("名字不对：%+v", messages[1].ToolCalls[0])
	}

	// 4. 序列化回去
	encoded := ToolCallsJSON(messages[1].ToolCalls)
	if !strings.Contains(encoded, "read_file") {
		t.Fatalf("应含名字：%q", encoded)
	}

	// 5. 描述
	desc := DescribeHistoryLoad(messages, nil)
	if !strings.Contains(desc, "3 message") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 写入路径的完整链路：门控 → 选择 → 截断 → 归档判定。
func TestHistoryPersistEndToEnd(t *testing.T) {
	tenant := CoerceTenantID("42")
	if tenant != 42 {
		t.Fatalf("租户不对：%d", tenant)
	}

	messages := []HistoryMessage{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: "问题"},
		{Role: "assistant", Content: strings.Repeat("长", 300_000)},
	}

	// 1. 门控
	if !ShouldPersistHistory("s1", tenant, len(messages), false) {
		t.Fatal("应通过")
	}
	// **no-retention 拦下**
	if ShouldPersistHistory("s1", tenant, len(messages), true) {
		t.Fatal("no-retention 应拦")
	}

	// 2. 选择（跳过 system）
	selected := SelectPersistableMessages(messages, nil)
	if len(selected) != 2 {
		t.Fatalf("应是 2 条：%d", len(selected))
	}

	// 3. 截断超长内容
	truncated := TruncateMessageContent(selected[1].Content, 0)
	if !strings.Contains(truncated, "truncated at 256000") {
		t.Fatalf("应按默认上限截断：%q", truncated[:60])
	}
	if !strings.Contains(truncated, "original 300000") {
		t.Fatalf("应含原始长度")
	}

	// 4. 归档判定（4 MiB 阈值）
	if ShouldArchiveContent(selected[0].Content) {
		t.Fatal("短内容不该归档")
	}
	bigContent := strings.Repeat("x", ArchiveThresholdBytes)
	if !ShouldArchiveContent(bigContent) {
		t.Fatal("大内容应归档")
	}
}
