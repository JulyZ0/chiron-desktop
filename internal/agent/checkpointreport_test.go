package agent

import (
	"strings"
	"testing"
)

func TestIngestUntrackedMax(t *testing.T) {
	if IngestUntrackedMax != 5000 {
		t.Fatalf("上限应为 5000，实际 %d", IngestUntrackedMax)
	}
}

// ---------- 产物摘要解析 ----------

func TestParseArtifactDigests(t *testing.T) {
	raw := `[
		{"name":"a.bin","sha256":"abc123","size":100},
		{"name":"b.bin","sha256":"def456"}
	]`

	digests := ParseArtifactDigests(raw)

	if len(digests) != 2 {
		t.Fatalf("应有 2 个：%d", len(digests))
	}
	if digests[0].Name != "a.bin" || digests[0].Size != 100 {
		t.Fatalf("第一个不对：%+v", digests[0])
	}
	// **size 缺失取 0**
	if digests[1].Size != 0 {
		t.Fatalf("缺失 size 应是 0：%d", digests[1].Size)
	}
}

// **缺 name 或 sha256 要跳过**。
func TestParseArtifactDigestsSkipsIncomplete(t *testing.T) {
	raw := `[
		{"name":"no-sha","size":1},
		{"sha256":"no-name","size":2},
		{"name":"","sha256":"empty","size":3},
		{"name":"ok","sha256":"good","size":4},
		"not an object",
		{"name":"good2","sha256":"hash2"}
	]`

	digests := ParseArtifactDigests(raw)

	if len(digests) != 2 {
		t.Fatalf("应只剩 2 个：%d (%+v)", len(digests), digests)
	}
	if digests[0].Name != "ok" || digests[1].Name != "good2" {
		t.Fatalf("幸存者不对：%+v", digests)
	}
}

// 四道提前返回。
func TestParseArtifactDigestsInvalid(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"空文本", ""},
		{"空白", "   "},
		{"非 JSON", "not json"},
		{"顶层是对象", `{"name":"a"}`},
		{"顶层是数字", `42`},
	}

	for _, c := range cases {
		if got := ParseArtifactDigests(c.raw); got != nil {
			t.Errorf("%s 应返回 nil：%v", c.name, got)
		}
	}
}

func TestArtifactDigestDict(t *testing.T) {
	digest := ArtifactDigest{Name: "a.bin", SHA256: "abc", Size: 42}
	dict := digest.Dict()

	if dict["name"] != "a.bin" {
		t.Fatalf("name 不对：%v", dict)
	}
	if dict["sha256"] != "abc" {
		t.Fatalf("sha256 不对：%v", dict)
	}
	if dict["size"] != int64(42) {
		t.Fatalf("size 不对：%v", dict)
	}
}

// ---------- 上报校验 ----------

func TestValidateCheckpointReport(t *testing.T) {
	// 全部合法
	errMsg := ValidateCheckpointReport(CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
		Succeeded: true,
		CommitSHA: "abc123",
	})
	if errMsg != "" {
		t.Fatalf("不该拒绝：%q", errMsg)
	}

	// 缺 session
	errMsg = ValidateCheckpointReport(CheckpointReportInput{Kind: "turn"})
	if !strings.Contains(errMsg, "session_id") {
		t.Fatalf("应说明缺 session：%q", errMsg)
	}

	// 缺 kind
	errMsg = ValidateCheckpointReport(CheckpointReportInput{SessionID: "s1"})
	if !strings.Contains(errMsg, "kind") {
		t.Fatalf("应说明缺 kind：%q", errMsg)
	}
}

// **成功但没有 commit sha → 拒绝**。
func TestValidateCheckpointReportInconsistent(t *testing.T) {
	errMsg := ValidateCheckpointReport(CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
		Succeeded: true,
		CommitSHA: "",
	})

	if errMsg == "" {
		t.Fatal("应拒绝矛盾状态")
	}
	if !strings.Contains(errMsg, "no commit sha") {
		t.Fatalf("应说明原因：%q", errMsg)
	}
}

// 失败但没有 commit sha 是合法的。
func TestValidateCheckpointReportFailedNoCommit(t *testing.T) {
	errMsg := ValidateCheckpointReport(CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
		Succeeded: false,
		CommitSHA: "",
	})

	if errMsg != "" {
		t.Fatalf("失败无 commit 应允许：%q", errMsg)
	}
}

// ---------- 截断 ----------

func TestTruncateUntracked(t *testing.T) {
	// 未超限：原样
	small := []string{"a", "b"}
	kept, truncated := TruncateUntracked(small)
	if len(kept) != 2 || truncated != 0 {
		t.Fatalf("不该截断：%d/%d", len(kept), truncated)
	}

	// 恰好上限
	exact := make([]string, IngestUntrackedMax)
	kept, truncated = TruncateUntracked(exact)
	if len(kept) != IngestUntrackedMax || truncated != 0 {
		t.Fatalf("恰好上限不该截断：%d/%d", len(kept), truncated)
	}

	// 超限
	over := make([]string, IngestUntrackedMax+250)
	kept, truncated = TruncateUntracked(over)
	if len(kept) != IngestUntrackedMax {
		t.Fatalf("应保留上限：%d", len(kept))
	}
	// **截断数要准确**
	if truncated != 250 {
		t.Fatalf("截断数不对：%d", truncated)
	}

	// nil
	kept, truncated = TruncateUntracked(nil)
	if len(kept) != 0 || truncated != 0 {
		t.Fatalf("nil 应是 0/0：%d/%d", len(kept), truncated)
	}
}

// ---------- 载荷 ----------

func TestBuildCheckpointPayload(t *testing.T) {
	payload := BuildCheckpointPayload(CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
		Succeeded: true,
		CommitSHA: "abc123",
		Untracked: []string{"a.txt", "b.txt"},
	}, "t1")

	if payload.SessionID != "s1" || payload.TurnID != "t1" {
		t.Fatalf("标识不对：%+v", payload)
	}
	if len(payload.Untracked) != 2 {
		t.Fatalf("未跟踪数不对：%d", len(payload.Untracked))
	}
	if payload.Truncated != 0 {
		t.Fatalf("不该截断：%d", payload.Truncated)
	}
}

// nil 未跟踪列表要变成空切片。
func TestBuildCheckpointPayloadNilUntracked(t *testing.T) {
	payload := BuildCheckpointPayload(CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
	}, "")

	if payload.Untracked == nil {
		t.Fatal("不该是 nil")
	}
	if len(payload.Untracked) != 0 {
		t.Fatalf("应是空：%v", payload.Untracked)
	}
}

// 超限时载荷要带上截断数。
func TestBuildCheckpointPayloadTruncation(t *testing.T) {
	over := make([]string, IngestUntrackedMax+10)
	for i := range over {
		over[i] = "f"
	}

	payload := BuildCheckpointPayload(CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
		Untracked: over,
	}, "")

	if len(payload.Untracked) != IngestUntrackedMax {
		t.Fatalf("应截到上限：%d", len(payload.Untracked))
	}
	if payload.Truncated != 10 {
		t.Fatalf("截断数不对：%d", payload.Truncated)
	}
}

func TestCheckpointPayloadDict(t *testing.T) {
	payload := CheckpointPayload{
		SessionID: "s1",
		Kind:      "turn",
		Succeeded: true,
		CommitSHA: "abc",
		Untracked: []string{"a"},
	}

	dict := payload.Dict()
	if dict["session_id"] != "s1" {
		t.Fatalf("session 不对：%v", dict)
	}
	if dict["commit_sha"] != "abc" {
		t.Fatalf("commit 不对：%v", dict)
	}

	// **截断数 0 时省略**
	if _, exists := dict["untracked_truncated"]; exists {
		t.Fatal("不该有截断字段")
	}

	// 有截断时输出
	payload.Truncated = 5
	if payload.Dict()["untracked_truncated"] != 5 {
		t.Fatal("应有截断数")
	}

	// 空 turn_id 与 commit_sha 省略
	minimal := CheckpointPayload{SessionID: "s", Kind: "k"}
	minimalDict := minimal.Dict()
	for _, key := range []string{"turn_id", "commit_sha"} {
		if _, exists := minimalDict[key]; exists {
			t.Errorf("%q 不该出现：%v", key, minimalDict)
		}
	}
}

// ---------- 目标解析 ----------

func TestResolveCheckpointTarget(t *testing.T) {
	// 显式给全
	target, ok := ResolveCheckpointTarget("https://gw", "tok", "https://fb", "fbtok")
	if !ok {
		t.Fatal("应有目标")
	}
	if target.BaseURL != "https://gw" || target.Token != "tok" {
		t.Fatalf("应用显式值：%+v", target)
	}

	// 回退
	target, ok = ResolveCheckpointTarget("", "", "https://fb", "fbtok")
	if !ok {
		t.Fatal("应回退")
	}
	if target.BaseURL != "https://fb" || target.Token != "fbtok" {
		t.Fatalf("回退不对：%+v", target)
	}

	// **没有地址 → 跳过**
	_, ok = ResolveCheckpointTarget("", "tok", "", "")
	if ok {
		t.Fatal("无地址应跳过")
	}

	// 空白地址也算没有
	_, ok = ResolveCheckpointTarget("   ", "tok", "", "")
	if ok {
		t.Fatal("空白应跳过")
	}

	// 有地址无 token 仍可上报
	target, ok = ResolveCheckpointTarget("https://gw", "", "", "")
	if !ok {
		t.Fatal("有地址应可上报")
	}
	if target.Token != "" {
		t.Fatalf("token 应是空：%q", target.Token)
	}
}

func TestDescribeCheckpointReport(t *testing.T) {
	// 成功带提交
	desc := DescribeCheckpointReport(CheckpointPayload{
		Kind: "turn", Succeeded: true, CommitSHA: "abcdef1234567890",
	})
	if !strings.Contains(desc, "succeeded") {
		t.Fatalf("应说明成功：%q", desc)
	}
	// 提交哈希应截断
	if strings.Contains(desc, "abcdef1234567890") {
		t.Fatalf("应截断哈希：%q", desc)
	}

	// 失败
	desc = DescribeCheckpointReport(CheckpointPayload{Kind: "turn"})
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说明失败：%q", desc)
	}

	// 截断
	desc = DescribeCheckpointReport(CheckpointPayload{
		Kind: "turn", Succeeded: true, CommitSHA: "abc", Truncated: 7,
	})
	if !strings.Contains(desc, "truncated by 7") {
		t.Fatalf("应说明截断数：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次检查点上报的完整链路。
func TestCheckpointReportEndToEnd(t *testing.T) {
	// 1. 解析产物摘要
	digests := ParseArtifactDigests(`[{"name":"build.zip","sha256":"deadbeef","size":2048}]`)
	if len(digests) != 1 {
		t.Fatalf("应有 1 个摘要：%d", len(digests))
	}

	// 2. 校验上报
	input := CheckpointReportInput{
		SessionID: "sess-1",
		Kind:      "turn",
		Succeeded: true,
		CommitSHA: "sha-abc",
		Untracked: []string{"new1.txt", "new2.txt"},
	}
	if errMsg := ValidateCheckpointReport(input); errMsg != "" {
		t.Fatalf("不该拒绝：%q", errMsg)
	}

	// 3. 构造载荷
	payload := BuildCheckpointPayload(input, "turn-7")
	if payload.Truncated != 0 {
		t.Fatalf("不该截断：%d", payload.Truncated)
	}

	// 4. 解析目标
	target, ok := ResolveCheckpointTarget("", "", "https://gateway.internal", "secret")
	if !ok {
		t.Fatal("应有目标")
	}
	if target.BaseURL != "https://gateway.internal" {
		t.Fatalf("目标不对：%+v", target)
	}

	// 5. 转字典
	dict := payload.Dict()
	if dict["commit_sha"] != "sha-abc" {
		t.Fatalf("载荷不对：%v", dict)
	}
}

// **矛盾状态被拦在上报之前**。
func TestCheckpointReportBlocksInconsistent(t *testing.T) {
	input := CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
		Succeeded: true,
		CommitSHA: "", // 成功但没有提交
	}

	errMsg := ValidateCheckpointReport(input)

	if errMsg == "" {
		t.Fatal("应拦住")
	}

	// 即使构造了载荷，调用方也不该上报
	payload := BuildCheckpointPayload(input, "")
	if payload.CommitSHA != "" {
		t.Fatal("不该凭空造出提交")
	}
}

// 大量未跟踪文件的截断链路。
func TestCheckpointReportTruncationEndToEnd(t *testing.T) {
	untracked := make([]string, IngestUntrackedMax+300)
	for i := range untracked {
		untracked[i] = "file"
	}

	input := CheckpointReportInput{
		SessionID: "s1",
		Kind:      "turn",
		Succeeded: true,
		CommitSHA: "abc",
		Untracked: untracked,
	}

	if errMsg := ValidateCheckpointReport(input); errMsg != "" {
		t.Fatalf("不该拒绝：%q", errMsg)
	}

	payload := BuildCheckpointPayload(input, "")

	if len(payload.Untracked) != IngestUntrackedMax {
		t.Fatalf("应截到上限：%d", len(payload.Untracked))
	}
	if payload.Truncated != 300 {
		t.Fatalf("应记录 300 条截断：%d", payload.Truncated)
	}
	if payload.Dict()["untracked_truncated"] != 300 {
		t.Fatal("字典应含截断数")
	}
}
