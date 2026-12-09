package agent

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUndoConstants(t *testing.T) {
	// 与 undo_stack.py:12-16 一致
	if MaxSnapshots != 20 {
		t.Fatalf("快照数应为 20，实际 %d", MaxSnapshots)
	}
	if SnapshotTTLSeconds != 86400 {
		t.Fatalf("TTL 应为 1 天，实际 %d", SnapshotTTLSeconds)
	}
	if MaxSnapshotBytes != 256*1024 {
		t.Fatalf("上限应为 256KB，实际 %d", MaxSnapshotBytes)
	}
	if SubagentSessionPrefix != "sub:" {
		t.Fatalf("前缀不对：%q", SubagentSessionPrefix)
	}
}

// ---------- 血缘解析 ----------

func TestLineageSessions(t *testing.T) {
	// 非子代理会话
	if got := LineageSessions("normal-session"); len(got) != 0 {
		t.Fatalf("普通会话不该有血缘：%v", got)
	}
	if got := LineageSessions(""); len(got) != 0 {
		t.Fatalf("空串不该有血缘：%v", got)
	}

	// 一层子代理
	got := LineageSessions("sub:parent:run1")
	if len(got) != 1 || got[0] != "parent" {
		t.Fatalf("应解析出 parent：%v", got)
	}

	// 格式不完整
	for _, input := range []string{"sub:", "sub:onlyparent", "sub::run"} {
		if got := LineageSessions(input); len(got) != 0 {
			t.Errorf("%q 不该有血缘：%v", input, got)
		}
	}
}

// **递归解析**：子代理还能再派子代理，链条可以任意深。
func TestLineageSessionsNested(t *testing.T) {
	// sub: 前缀套着 sub: 前缀
	// "sub:sub:grandparent:run2:run1" → body="sub:grandparent:run2:run1"
	// rpartition(":") → parent="sub:grandparent:run2"
	got := LineageSessions("sub:sub:grandparent:run2:run1")

	if len(got) < 1 {
		t.Fatalf("应有血缘：%v", got)
	}
	if got[0] != "sub:grandparent:run2" {
		t.Fatalf("第一层祖先不对：%v", got)
	}
	// 递归之后应该还有
	if len(got) < 2 {
		t.Fatalf("应递归解析出更多：%v", got)
	}
}

// ---------- 去重指纹 ----------

func TestFingerprint(t *testing.T) {
	snapshot := Snapshot{
		Path:    "/ws/file.txt",
		Existed: true,
		Content: "内容",
		Tool:    "write_file",
		At:      1796916600.123456,
	}

	first := Fingerprint(snapshot)
	if first == "" {
		t.Fatal("指纹不该为空")
	}
	// 确定性
	if Fingerprint(snapshot) != first {
		t.Fatal("同一快照应得同一指纹")
	}

	// 各字段变化都会改变指纹
	changed := snapshot
	changed.Content = "别的"
	if Fingerprint(changed) == first {
		t.Fatal("内容变化应改变指纹")
	}

	changed = snapshot
	changed.Existed = false
	if Fingerprint(changed) == first {
		t.Fatal("existed 变化应改变指纹")
	}

	changed = snapshot
	changed.Path = "/ws/other.txt"
	if Fingerprint(changed) == first {
		t.Fatal("路径变化应改变指纹")
	}
}

// base64 优先于文本形式。
func TestFingerprintPrefersB64(t *testing.T) {
	snapshot := Snapshot{
		Path:       "/ws/f",
		Existed:    true,
		Content:    "文本",
		ContentB64: "YmFzZTY0",
		Tool:       "t",
		At:         1,
	}

	withB64 := Fingerprint(snapshot)
	// 去掉 b64 后指纹应变化
	snapshot.ContentB64 = ""
	withoutB64 := Fingerprint(snapshot)

	if withB64 == withoutB64 {
		t.Fatal("base64 应参与指纹")
	}
}

// 用控制字符作分隔符：路径与内容里出现普通分隔符的概率不低。
func TestFingerprintSeparator(t *testing.T) {
	// 两个不同的快照不该因为字段拼接方式而撞车
	a := Snapshot{Path: "/a", Tool: "b", At: 1}
	b := Snapshot{Path: "/a\x1fb", Tool: "", At: 1}

	if Fingerprint(a) == Fingerprint(b) {
		t.Fatal("不同的快照不该撞车")
	}
}

// ---------- 描述 ----------

func TestSnapshotDescribe(t *testing.T) {
	// 文件存在
	snapshot := Snapshot{
		Path:    "/ws/file.txt",
		Existed: true,
		Content: strings.Repeat("x", 100),
		Tool:    "write_file",
	}
	desc := snapshot.Describe()

	if !strings.Contains(desc, "write_file") {
		t.Fatalf("应含工具名：%q", desc)
	}
	if !strings.Contains(desc, "/ws/file.txt") {
		t.Fatalf("应含路径：%q", desc)
	}
	if !strings.Contains(desc, "100 字节") {
		t.Fatalf("应含大小：%q", desc)
	}

	// 文件不存在
	missing := Snapshot{Path: "/ws/new.txt", Existed: false, Tool: "write_file"}
	desc = missing.Describe()
	if !strings.Contains(desc, "此前不存在") {
		t.Fatalf("应说明此前不存在：%q", desc)
	}
}

// ---------- 键 ----------

func TestUndoKey(t *testing.T) {
	if got := UndoKey("session-1"); got != "undo:session-1" {
		t.Fatalf("键不对：%q", got)
	}
	// 空会话用占位名
	if got := UndoKey(""); got != "undo:nosession" {
		t.Fatalf("空会话应用占位名：%q", got)
	}
}

// ---------- 目标匹配 ----------

func TestSameTarget(t *testing.T) {
	root := t.TempDir()
	absPath := filepath.Join(root, "file.txt")

	// 完全相同
	if !SameTarget(absPath, absPath, root) {
		t.Fatal("同一路径应匹配")
	}

	// 相对路径按工作区解析
	if !SameTarget(absPath, "file.txt", root) {
		t.Fatal("相对路径应能匹配")
	}

	// 不同文件
	if SameTarget(absPath, filepath.Join(root, "other.txt"), root) {
		t.Fatal("不同文件不该匹配")
	}
}

// **比不出来时返回 false**：宁可多留一条快照，也不能误删别人的文件。
func TestSameTargetUnknown(t *testing.T) {
	// 相对路径但没有工作区根
	if SameTarget("/abs/file.txt", "rel.txt", "") {
		t.Fatal("无工作区根时不该匹配相对路径")
	}
}

// ---------- 快照内容 ----------

// **base64 优先**：它是字节精确的。
func TestSnapshotBytes(t *testing.T) {
	original := []byte{0x00, 0xFF, 0xFE, 0x01} // 非 UTF-8 字节
	snapshot := Snapshot{
		ContentB64: base64.StdEncoding.EncodeToString(original),
		Content:    "失真的文本",
	}

	got := SnapshotBytes(snapshot)
	if len(got) != len(original) {
		t.Fatalf("应按 base64 解码：%v", got)
	}
	for i := range original {
		if got[i] != original[i] {
			t.Fatalf("字节 %d 不对：%v", i, got)
		}
	}
}

// 坏 base64 退回文本形式。
func TestSnapshotBytesFallback(t *testing.T) {
	snapshot := Snapshot{ContentB64: "!!!invalid!!!", Content: "文本内容"}
	got := SnapshotBytes(snapshot)

	if string(got) != "文本内容" {
		t.Fatalf("应退回文本：%q", got)
	}
}

// ---------- 边界校验 ----------

// **无法校验时也拒绝**：写入的风险大于收益。
func TestVerifyWorkspaceBoundary(t *testing.T) {
	root := t.TempDir()

	// 工作区内
	if msg := VerifyWorkspaceBoundary(filepath.Join(root, "a.txt"), root); msg != "" {
		t.Fatalf("工作区内应通过：%q", msg)
	}
	// 工作区外
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	msg := VerifyWorkspaceBoundary(outside, root)
	if msg == "" {
		t.Fatal("工作区外应拒绝")
	}
	if !strings.HasPrefix(msg, RestoreRefused) {
		t.Fatalf("应是 refused：%q", msg)
	}

	// 没有工作区根
	if msg := VerifyWorkspaceBoundary("/any/path", ""); msg == "" {
		t.Fatal("无工作区根应拒绝")
	}
}

// ---------- 还原结果 ----------

func TestIsRestoreFailure(t *testing.T) {
	failures := []string{
		"failed to restore /x",
		"refused: /x is outside the workspace",
	}
	for _, msg := range failures {
		if !IsRestoreFailure(msg) {
			t.Errorf("%q 应判定为失败", msg)
		}
	}

	successes := []string{
		"restored /x（10 字节）",
		"removed /x（它是那次写入新建的）",
		"/x 已不存在（无需处理）",
	}
	for _, msg := range successes {
		if IsRestoreFailure(msg) {
			t.Errorf("%q 不该判定为失败", msg)
		}
	}
}

// 失败时附上「是否已放回」的说明——这决定了用户能不能重试。
func TestInterpretRestore(t *testing.T) {
	// 成功
	outcome := InterpretRestore("restored /x（10 字节）", false)
	if outcome.Requeue {
		t.Fatal("成功不该放回")
	}
	if strings.Contains(outcome.Message, "可重试") {
		t.Fatal("成功不该提重试")
	}

	// 失败且已放回
	outcome = InterpretRestore("failed to restore /x", true)
	if !outcome.Requeue {
		t.Fatal("失败应放回")
	}
	if !strings.Contains(outcome.Message, "可重试") {
		t.Fatalf("应提示可重试：%q", outcome.Message)
	}

	// 失败且未放回
	outcome = InterpretRestore("failed to restore /x", false)
	if !outcome.Requeue {
		t.Fatal("失败应标记放回")
	}
	if !strings.Contains(outcome.Message, "无法重试") {
		t.Fatalf("应提示无法重试：%q", outcome.Message)
	}
}

func TestRestoreMessage(t *testing.T) {
	// 写回
	msg := RestoreMessage(RestoreRestored, "/ws/a.txt", 100)
	if !strings.Contains(msg, "restored") || !strings.Contains(msg, "100 字节") {
		t.Fatalf("消息不对：%q", msg)
	}

	// 删除
	msg = RestoreMessage(RestoreRemoved, "/ws/new.txt", 0)
	if !strings.Contains(msg, "removed") || !strings.Contains(msg, "新建的") {
		t.Fatalf("消息不对：%q", msg)
	}

	// 无需处理
	msg = RestoreMessage("none", "/ws/gone.txt", 0)
	if !strings.Contains(msg, "无需处理") {
		t.Fatalf("消息不对：%q", msg)
	}
}

// ---------- 安全写入 ----------

func TestWriteNoFollow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")

	if err := WriteNoFollow(path, []byte("内容")); err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读不到：%v", err)
	}
	if string(data) != "内容" {
		t.Fatalf("内容不对：%q", data)
	}
}

// 覆盖已有文件。
func TestWriteNoFollowOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")

	_ = os.WriteFile(path, []byte("旧内容"), 0o600)
	if err := WriteNoFollow(path, []byte("新内容")); err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	data, _ := os.ReadFile(path)
	if string(data) != "新内容" {
		t.Fatalf("应被覆盖：%q", data)
	}
}

// **拒绝穿过符号链接**：否则撤销功能会成为越权写入的通道。
func TestWriteNoFollowRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.txt")
	link := filepath.Join(dir, "link.txt")

	if err := os.WriteFile(target, []byte("原内容"), 0o600); err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skip("当前环境不支持符号链接")
	}

	err := WriteNoFollow(link, []byte("恶意内容"))
	if err == nil {
		t.Fatal("应拒绝穿过符号链接")
	}
	if !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("原因应说明：%v", err)
	}

	// 目标文件不该被改动
	data, _ := os.ReadFile(target)
	if string(data) != "原内容" {
		t.Fatalf("目标文件不该被改：%q", data)
	}
}

// ---------- 提示消息 ----------

// **明确告诉用户这次写入不可撤销**，而不是悄悄降级。
func TestSnapshotMessages(t *testing.T) {
	msg := SnapshotTooLargeMessage(MaxSnapshotBytes)
	if !strings.Contains(msg, "NOT be undoable") {
		t.Fatalf("应明确说明不可撤销：%q", msg)
	}
	if !strings.Contains(msg, "256KB") {
		t.Fatalf("应说明上限：%q", msg)
	}

	// 默认上限
	msg = SnapshotTooLargeMessage(0)
	if !strings.Contains(msg, "256KB") {
		t.Fatalf("应用默认上限：%q", msg)
	}

	if !strings.Contains(SnapshotUnavailableMessage, "NOT be undoable") {
		t.Fatalf("应明确说明：%q", SnapshotUnavailableMessage)
	}
}
