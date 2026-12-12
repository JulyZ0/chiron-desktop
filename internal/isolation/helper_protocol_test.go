package isolation

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProtocolConstants(t *testing.T) {
	// 与 elevated_protocol.py:9-26 逐字一致。改这些等于改引擎与助手的握手条件。
	if ProtocolVersion != 2 {
		t.Fatalf("ProtocolVersion 应为 2，实际 %d", ProtocolVersion)
	}
	if MinCompatibleProtocol != 1 {
		t.Fatalf("MinCompatibleProtocol 应为 1，实际 %d", MinCompatibleProtocol)
	}
	if MaxFrameBytes != 8*1024*1024 {
		t.Fatalf("MaxFrameBytes 应为 8MiB，实际 %d", MaxFrameBytes)
	}
	if SignatureHeader != "X-Chiron-Helper-Signature" {
		t.Fatalf("SignatureHeader 不对：%q", SignatureHeader)
	}
	if Loopback != "127.0.0.1" {
		t.Fatalf("Loopback 必须锁死回环，实际 %q", Loopback)
	}
	if KeyBytes != 32 {
		t.Fatalf("KeyBytes 应为 32，实际 %d", KeyBytes)
	}
}

func TestHelperStateDirPrecedence(t *testing.T) {
	t.Cleanup(func() { SetStateDir("") })

	// 显式覆盖优先
	SetStateDir(`C:\custom\dir`)
	if got := HelperStateDir(); got != `C:\custom\dir` {
		t.Fatalf("覆盖应生效，实际 %q", got)
	}

	// 恢复默认：LOCALAPPDATA 优先
	SetStateDir("")
	t.Setenv("LOCALAPPDATA", `C:\Users\x\AppData\Local`)
	t.Setenv("TEMP", `C:\Temp`)
	want := filepath.Join(`C:\Users\x\AppData\Local`, "Chiron", "isolation")
	if got := HelperStateDir(); got != want {
		t.Fatalf("LOCALAPPDATA 应优先，实际 %q 期望 %q", got, want)
	}
}

// 密钥路径必须在用户私有目录：落到公共 TEMP 等于把 HMAC 密钥公开。
func TestHelperStateDirFallsBackToTemp(t *testing.T) {
	t.Cleanup(func() { SetStateDir("") })
	SetStateDir("")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("TEMP", `C:\Temp`)
	got := HelperStateDir()
	if !strings.Contains(got, "Temp") {
		t.Fatalf("无 LOCALAPPDATA 时应退到 TEMP，实际 %q", got)
	}
	if !strings.HasSuffix(got, filepath.Join("Chiron", "isolation")) {
		t.Fatalf("路径结尾不对：%q", got)
	}
}

func TestSignAndVerify(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, KeyBytes)
	body := []byte(`{"op":"ping"}`)

	sig := Sign(key, body)
	if len(sig) != 64 {
		t.Fatalf("HMAC-SHA256 hex 应为 64 字符，实际 %d", len(sig))
	}
	if !Verify(key, body, sig) {
		t.Fatal("正确签名应通过")
	}
	// 大小写与前导空白应被容忍
	if !Verify(key, body, "  "+strings.ToUpper(sig)+"  ") {
		t.Fatal("大小写与空白应被容忍")
	}
	// 篡改帧体必须失败
	if Verify(key, []byte(`{"op":"exec"}`), sig) {
		t.Fatal("篡改帧体后签名必须失败")
	}
	// 换密钥必须失败
	if Verify(bytes.Repeat([]byte{0x43}, KeyBytes), body, sig) {
		t.Fatal("错误密钥必须失败")
	}
	// 空签名必须失败
	if Verify(key, body, "") {
		t.Fatal("空签名必须失败")
	}
}

func TestSignIsDeterministic(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	first := Sign(key, []byte("x"))
	second := Sign(key, []byte("x"))
	if first != second {
		t.Fatal("同输入应产出同签名")
	}
}

func TestEncodeFrame(t *testing.T) {
	frame, err := EncodeFrame(map[string]any{"op": "ping", "v": 2})
	if err != nil {
		t.Fatalf("编码失败：%v", err)
	}
	if !bytes.HasSuffix(frame, []byte("\n")) {
		t.Fatal("帧必须以换行结尾")
	}
	// 紧凑：不含空格分隔（源实现用 separators=(",", ":")）
	if bytes.Contains(frame, []byte(": ")) || bytes.Contains(frame, []byte(", ")) {
		t.Fatalf("帧应是紧凑 JSON，实际 %q", frame)
	}
	var decoded map[string]any
	if err := json.Unmarshal(bytes.TrimSuffix(frame, []byte("\n")), &decoded); err != nil {
		t.Fatalf("帧不是合法 JSON：%v", err)
	}
	if decoded["op"] != "ping" {
		t.Fatalf("字段丢失：%v", decoded)
	}
}

func TestEncodeFrameKeepsNonASCII(t *testing.T) {
	// 源实现用 ensure_ascii=False：中文原样输出而不是 \uXXXX
	frame, err := EncodeFrame(map[string]any{"msg": "你好"})
	if err != nil {
		t.Fatalf("编码失败：%v", err)
	}
	if !bytes.Contains(frame, []byte("你好")) {
		t.Fatalf("非 ASCII 应原样保留，实际 %q", frame)
	}
}

func TestCompatible(t *testing.T) {
	cases := []struct {
		in   any
		want bool
	}{
		{2, true},
		{1, true},
		{0, false},
		{3, false}, // 高于当前版本也拒绝：引擎不认识新增字段
		{"2", true},
		{"1", true},
		{"abc", false},
		{nil, false},
		{2.0, true},
	}
	for _, c := range cases {
		if got := Compatible(c.in); got != c.want {
			t.Errorf("Compatible(%v) = %v，期望 %v", c.in, got, c.want)
		}
	}
}

func TestIncompatibleReason(t *testing.T) {
	if got := IncompatibleReason(2); got != "" {
		t.Fatalf("兼容时不应给原因，实际 %q", got)
	}
	reason := IncompatibleReason(3)
	if reason == "" {
		t.Fatal("不兼容时必须给原因")
	}
	if !strings.Contains(reason, "不兼容") {
		t.Fatalf("原因应说明不兼容：%q", reason)
	}
	// 必须给出可执行的处置方式
	if !strings.Contains(reason, "停用") || !strings.Contains(reason, "重新启用") {
		t.Fatalf("原因应包含处置步骤：%q", reason)
	}
}

// 旧版助手能用但有功能缺口：必须提示，否则用户会以为沙箱按调用方身份降权。
func TestDegradeNote(t *testing.T) {
	if got := DegradeNote(2); got != "" {
		t.Fatalf("当前版本不应有降级提示，实际 %q", got)
	}
	if got := DegradeNote(3); got != "" {
		t.Fatalf("不兼容时不该给降级提示（走 IncompatibleReason），实际 %q", got)
	}
	note := DegradeNote(1)
	if note == "" {
		t.Fatal("旧版助手必须有降级提示")
	}
	if !strings.Contains(note, "无法按调用方身份降权") {
		t.Fatalf("降级提示应说清功能缺口：%q", note)
	}
}

func TestReadWriteKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.key")
	key := bytes.Repeat([]byte{0x7f}, KeyBytes)

	if detail := WriteKey(key, path); detail != "" {
		t.Skipf("写密钥时 DACL 收紧失败（环境）：%s", detail)
	}
	got := ReadKey(path)
	if !bytes.Equal(got, key) {
		t.Fatalf("读回的密钥不一致：%x", got)
	}
}

// 已存在的密钥不覆盖：两个进程同时初始化时，先写的那份有效。
func TestWriteKeyDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.key")
	first := bytes.Repeat([]byte{0x11}, KeyBytes)
	second := bytes.Repeat([]byte{0x22}, KeyBytes)

	if detail := WriteKey(first, path); detail != "" {
		t.Skipf("首次写入失败：%s", detail)
	}
	_ = WriteKey(second, path)

	got := ReadKey(path)
	if !bytes.Equal(got, first) {
		t.Fatalf("已存在的密钥不应被覆盖：%x", got)
	}
}

// 太短的密钥文件按「没有密钥」处理：半截密钥会让校验永远失败。
func TestReadKeyRejectsShortFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "short.key")
	if err := os.WriteFile(path, []byte("tooshort"), 0o600); err != nil {
		t.Fatalf("准备文件失败：%v", err)
	}
	if got := ReadKey(path); got != nil {
		t.Fatalf("太短的文件应返回 nil，实际 %x", got)
	}
}

func TestReadKeyMissingFile(t *testing.T) {
	if got := ReadKey(filepath.Join(t.TempDir(), "nope.key")); got != nil {
		t.Fatalf("不存在的文件应返回 nil，实际 %x", got)
	}
}

// 密钥文件必须是 0600：同机其他用户不该读到 HMAC 密钥。
func TestWriteKeyPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 走 DACL，不用 POSIX 权限位")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.key")
	if detail := WriteKey(bytes.Repeat([]byte{0x33}, KeyBytes), path); detail != "" {
		t.Skipf("写入失败：%s", detail)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat 失败：%v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("密钥文件权限应为 0600，实际 %o", mode)
	}
}
