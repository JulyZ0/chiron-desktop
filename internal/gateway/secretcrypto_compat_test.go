package gateway

import (
	"encoding/base64"
	"testing"
)

// 这些固定值由 Python 侧生成（python-engine/app/knowledge/crypto.py），
// 用来验证 Go 实现与存量数据格式完全一致。
//
// 生成命令：
//
//	PYTHONPATH=python-engine python -c "
//	from app.knowledge.crypto import encrypt_secret, derive_key, key_fingerprint
//	import base64
//	s = 'test-app-secret-at-least-32-chars-long'
//	print(encrypt_secret('cross-check-plaintext', s))
//	print(base64.b64encode(derive_key(s)).decode())
//	print(key_fingerprint('sk-test-key'))"
//
// 这三项任何一项对不上，都意味着生产库里已有的密钥无法解密。
const (
	pyAppSecret       = "test-app-secret-at-least-32-chars-long"
	pyV1Ciphertext    = "v1:zJBMhDtRVLU/FD3LdIMf43vylHchJeexJH6sSCbTV9XPMo4PNwIMAb+MF71icjhXMA=="
	pyDerivedKeyB64   = "iLOkv+XyGuW5pWmcfATIrsmjFDQk3CxG9Ef4s9dtnZM="
	pyKeyFingerprint  = "0d62f396c1317066"
	pyPlaintextOrigin = "cross-check-plaintext"
)

// Go 派生的密钥必须与 Python 逐字节一致。
func TestDerivedKeyMatchesPython(t *testing.T) {
	want, err := base64.StdEncoding.DecodeString(pyDerivedKeyB64)
	if err != nil {
		t.Fatalf("fixture 解不开：%v", err)
	}
	got, err := DeriveKey(pyAppSecret)
	if err != nil {
		t.Fatalf("派生失败：%v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("密钥长度不同：%d vs %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("密钥第 %d 字节不同：%02x vs %02x", i, got[i], want[i])
		}
	}
}

// 最关键的一条：Go 必须能解开 Python 加密的存量密文。
func TestDecryptPythonCiphertext(t *testing.T) {
	decrypted, err := DecryptSecret(pyV1Ciphertext, pyAppSecret)
	if err != nil {
		t.Fatalf("解不开 Python 的密文（格式不兼容）：%v", err)
	}
	if decrypted != pyPlaintextOrigin {
		t.Fatalf("明文不对：%q", decrypted)
	}
}

func TestFingerprintMatchesPython(t *testing.T) {
	if got := KeyFingerprint("sk-test-key"); got != pyKeyFingerprint {
		t.Fatalf("指纹不一致：%q vs %q", got, pyKeyFingerprint)
	}
}

// 反向验证：Go 加密的内容要能被 Python 解开。
// 这里只能验证格式自洽（前缀 + base64 + 长度），真正的跨语言解由外部脚本做。
func TestGoCiphertextFormatIsPythonCompatible(t *testing.T) {
	ciphertext, err := EncryptSecret(pyPlaintextOrigin, pyAppSecret)
	if err != nil {
		t.Fatalf("加密失败：%v", err)
	}

	// 前缀一致
	if ciphertext[:len(CipherVersionV1)] != CipherVersionV1 {
		t.Fatalf("前缀不对：%q", ciphertext[:3])
	}
	// base64 用标准字母表与 padding（Python 的 b64encode 也是这样）
	body := ciphertext[len(CipherVersionV1):]
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("Go 产出的 base64 不被标准解码器接受：%v", err)
	}
	// nonce(12) + 密文(明文长度) + tag(16)
	wantLen := NonceSize + len(pyPlaintextOrigin) + 16
	if len(raw) != wantLen {
		t.Fatalf("密文长度不对：%d 期望 %d", len(raw), wantLen)
	}
}
