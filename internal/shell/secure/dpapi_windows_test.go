//go:build windows

// dpapi_windows_test.go 验证真实的 DPAPI 后端：这条约束是「不能降级成明文」，
// 因此必须对真实 crypt32 调用做一次往返，而不是只测替身。
package secure

import (
	"bytes"
	"testing"
)

// TestDPAPIRoundTrip 真实加解密往返：密文与明文不同，且能还原。
func TestDPAPIRoundTrip(t *testing.T) {
	box := dpapiBox{}
	available, err := box.Available()
	if err != nil || !available {
		t.Fatalf("Windows 上 DPAPI 应始终可用: available=%v err=%v", available, err)
	}
	plaintext := []byte(`{"v":2,"origin":"https://api.example.com:443","token":"secret-token"}`)
	ciphertext, err := box.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("CryptProtectData 失败: %v", err)
	}
	if len(ciphertext) == 0 {
		t.Fatal("密文为空")
	}
	if bytes.Contains(ciphertext, plaintext) || bytes.Contains(ciphertext, []byte("secret-token")) {
		t.Fatal("密文里出现了明文")
	}
	restored, err := box.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("CryptUnprotectData 失败: %v", err)
	}
	if !bytes.Equal(restored, plaintext) {
		t.Fatalf("往返不一致: %q", string(restored))
	}
}

// TestDPAPIFailsClosed 覆盖异常输入：空明文与坏密文都必须报错。
func TestDPAPIFailsClosed(t *testing.T) {
	box := dpapiBox{}
	if _, err := box.Encrypt(nil); err == nil {
		t.Fatal("空明文加密必须报错")
	}
	if _, err := box.Decrypt(nil); err == nil {
		t.Fatal("空密文解密必须报错")
	}
	if _, err := box.Decrypt([]byte("not a dpapi blob")); err == nil {
		t.Fatal("坏密文解密必须报错")
	}
}

// TestProbeSecretBoxWithRealDPAPI 覆盖可用性自检：真实 DPAPI 下必须判定可用。
func TestProbeSecretBoxWithRealDPAPI(t *testing.T) {
	probe := &probeSecretBox{}
	if !probe.probeOnce(dpapiBox{}) {
		t.Fatalf("真实 DPAPI 的自检应通过: %v", probe.probe)
	}
	// 自检结果必须缓存：第二次不再真正调用。
	if !probe.probeOnce(dpapiBox{}) {
		t.Fatal("自检结果应被缓存为可用")
	}
}

// TestProbeSecretBoxRejectsUnavailable 覆盖「探测失败即视为不可用」。
func TestProbeSecretBoxRejectsUnavailable(t *testing.T) {
	probe := &probeSecretBox{}
	if probe.probeOnce(fakeBox{available: false}) {
		t.Fatal("加密不可用时自检必须失败")
	}
}
