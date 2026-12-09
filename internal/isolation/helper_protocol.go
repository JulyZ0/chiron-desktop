package isolation

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 提权助手协议常量。对应 elevated_protocol.py:9-26。
const (
	// ProtocolVersion 是引擎期望的协议版本。
	ProtocolVersion = 2
	// MinCompatibleProtocol 是仍能合作的最低版本。
	MinCompatibleProtocol = 1
	// MaxFrameBytes 单帧上限 8MiB：超过这个量级的帧大概率是协议错乱而不是真的数据。
	MaxFrameBytes = 8 * 1024 * 1024
	// SignatureHeader 是携带 HMAC 签名的 HTTP 头。
	SignatureHeader = "X-Chiron-Helper-Signature"
	// Loopback 助手只监听回环。
	Loopback = "127.0.0.1"
	// KeyBytes 是 HMAC 密钥长度。
	KeyBytes = 32

	// SocketTimeoutSeconds / PingTimeoutSeconds 是客户端超时。
	SocketTimeoutSeconds = 30.0
	PingTimeoutSeconds   = 2.0
)

var helperStateDirOverride string

// SetStateDir 覆盖助手状态目录，空串表示恢复默认。对应 set_state_dir。
//
// 主要给测试用：真实路径落在 %LOCALAPPDATA% 下，测试不该污染那里。
func SetStateDir(path string) {
	helperStateDirOverride = path
}

// HelperStateDir 返回助手密钥与端口文件的目录。
//
// 对应 helper_state_dir。三级回退：LOCALAPPDATA → TEMP → 当前目录。
// 这三级的顺序不能改：密钥文件必须落在用户私有目录，落到公共 TEMP 就等于泄漏。
func HelperStateDir() string {
	if helperStateDirOverride != "" {
		return helperStateDirOverride
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.Getenv("TEMP")
	}
	if base == "" {
		base, _ = os.Getwd()
	}
	return filepath.Join(base, "Chiron", "isolation")
}

// KeyPath 返回 HMAC 密钥文件路径。
func KeyPath() string { return filepath.Join(HelperStateDir(), "helper.key") }

// PortPath 返回助手端口文件路径。
func PortPath() string { return filepath.Join(HelperStateDir(), "helper.port") }

// Sign 对帧体做 HMAC-SHA256，返回小写 hex。
//
// 对应 elevated_protocol.py:53 的 sign。用 HMAC 而不是裸 SHA256：
// 密钥只在引擎与助手之间共享，签名能证明请求来自引擎而不是本机任意进程。
func Sign(key, body []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify 恒定时间比较签名。
//
// 对应 verify。必须用 hmac.Equal 而不是字符串比较：
// 普通的 == 会在第一个不同字节处提前返回，攻击者能据此逐字节猜出正确签名。
func Verify(key, body []byte, provided string) bool {
	if provided == "" {
		return false
	}
	expected := Sign(key, body)
	return hmac.Equal([]byte(expected), []byte(strings.ToLower(strings.TrimSpace(provided))))
}

// EncodeFrame 把载荷编码成一行紧凑 JSON（以换行结尾）。
//
// 对应 encode_frame。用 json.Marshal 而不是 Encoder：后者会附加换行且不接受
// 自定义分隔符，而这里要的正是「紧凑 + 单个结尾换行」。
func EncodeFrame(payload any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("isolation: 编码帧: %w", err)
	}
	return append(encoded, '\n'), nil
}

// Compatible 判断助手版本能否与当前引擎合作。
//
// 对应 compatible。接受区间是 [MinCompatibleProtocol, ProtocolVersion]：
// 高于当前版本说明助手的协议比引擎新，也拒绝——引擎不认识新增字段的语义。
func Compatible(version any) bool {
	value, ok := toInt(version)
	if !ok {
		return false
	}
	return value >= MinCompatibleProtocol && value <= ProtocolVersion
}

// IncompatibleReason 给出不兼容的具体说明，兼容时返回空串。
func IncompatibleReason(version any) string {
	if Compatible(version) {
		return ""
	}
	return fmt.Sprintf(
		"提权助手协议版本 %v 与引擎 %d 不兼容（支持 %d..%d）——"+
			"请在设置页停用后重新启用「受限令牌执行助手」，引擎会拉起当前版本的助手",
		version, ProtocolVersion, MinCompatibleProtocol, ProtocolVersion,
	)
}

// DegradeNote 说明「能合作但有功能缺口」的情况。
//
// 对应 degrade_note。旧版助手只能用自身令牌起受限进程，无法按调用方身份降权——
// 这个差异必须让用户看见，否则会以为沙箱强制执行的是调用方的身份。
func DegradeNote(version any) string {
	if !Compatible(version) {
		return ""
	}
	value, _ := toInt(version)
	if value >= ProtocolVersion {
		return ""
	}
	return fmt.Sprintf(
		"提权助手协议版本 %d 低于引擎 %d；该助手只能用自身（可能已提权）的令牌起受限进程，"+
			"无法按调用方身份降权。请在设置页停用后重新启用助手升级到 v%d",
		value, ProtocolVersion, ProtocolVersion,
	)
}

// toInt 把任意版本表示转成 int。对应源实现的 int() 尝试。
func toInt(raw any) (int, bool) {
	switch typed := raw.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		var parsed int
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// ReadKey 读 HMAC 密钥，文件不存在或太短时返回 nil。
//
// 对应 read_key。太短也算无效：半截密钥会让签名校验永远失败，
// 不如明确当成"没有密钥"让上层重新生成。
func ReadKey(path string) []byte {
	if path == "" {
		path = KeyPath()
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < KeyBytes {
		return nil
	}
	return raw[:KeyBytes]
}

// WriteKey 写 HMAC 密钥。
//
// 对应 write_key。用 O_EXCL 创建：已存在时不覆盖，返回空提示而不是错误——
// 两个进程同时初始化时，先写的那份就是有效密钥，后者应当去读它。
//
// 返回值是「写入成功但 DACL 没收紧」之类的附加提示，空串表示完全正常。
func WriteKey(key []byte, path string) string {
	if path == "" {
		path = KeyPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Sprintf("创建密钥目录失败: %v", err)
	}

	handle, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return ""
		}
		return fmt.Sprintf("写入密钥失败: %v", err)
	}
	if _, writeErr := handle.Write(key); writeErr != nil {
		_ = handle.Close()
		return fmt.Sprintf("写入密钥失败: %v", writeErr)
	}
	_ = handle.Close()

	// 收紧 DACL：密钥文件默认继承父目录权限，可能被同机其他用户读到。
	if err := hardenKeyFile(path); err != nil {
		return fmt.Sprintf("密钥文件 DACL 未收紧: %v", err)
	}
	return ""
}
