//go:build windows

// secretbox_windows.go 是 DPAPI（CryptProtectData/CryptUnprotectData）实现。
//
// 为什么必须是 DPAPI：这是 Electron safeStorage 在 Windows 上的底层，也是唯一
// 「密钥由系统托管、绑定当前用户」的等价物。换成自管密钥文件就等于把密钥和密文
// 放在同一目录，安全强度下降，不允许。
//
// 参数选择与 Chromium（Electron 底层）一致：
//   - 用户作用域（不传 CRYPTPROTECT_LOCAL_MACHINE），换用户/换机器解不开
//   - CRYPTPROTECT_UI_FORBIDDEN，绝不允许弹系统 UI 卡住调用线程
//
// 已知不确定点（见 2c 交付说明）：Chromium 部分版本给 DPAPI 传了固定 entropy，
// 本实现不传 entropy，因此「用 Go 读 Electron 写的历史 token.bin」不保证成功。
// 读失败走的是源实现本来就有的降级分支（token 视为空 / 2FA 视为 unreadable 需显式重置），
// 不会放行，也不会回退到明文。
package secure

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

const cryptProtectUIForbidden = 0x00000001

// dataBlob 对应 Windows 的 DATA_BLOB。
type dataBlob struct {
	size uint32
	data *byte
}

var (
	crypt32DLL             = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = crypt32DLL.NewProc("CryptProtectData")
	procCryptUnprotect     = crypt32DLL.NewProc("CryptUnprotectData")
	kernel32DLL            = syscall.NewLazyDLL("kernel32.dll")
	procLocalFree          = kernel32DLL.NewProc("LocalFree")
	errDPAPICallFailed     = errors.New("secure: DPAPI 调用失败")
	errDPAPIEmptyPlaintext = errors.New("secure: DPAPI 输入为空")
)

// dpapiBox 是 secretBox 的 Windows 实现。
type dpapiBox struct{}

// newDefaultSecretBox 返回平台默认的加密后端。
func newDefaultSecretBox() secretBox { return dpapiBox{} }

func blobFromBytes(src []byte) dataBlob {
	if len(src) == 0 {
		return dataBlob{}
	}
	// #nosec G115 —— DPAPI blob 大小受系统上限约束，远小于 4 GiB。
	return dataBlob{size: uint32(len(src)), data: &src[0]}
}

func bytesFromBlob(blob dataBlob) []byte {
	if blob.data == nil || blob.size == 0 {
		return nil
	}
	out := make([]byte, int(blob.size))
	copy(out, unsafe.Slice(blob.data, int(blob.size)))
	return out
}

// Available 恒为 true：DPAPI 是 Windows 内置能力。真正的可用性由 probeSecretBox
// 做一次实打实的往返来确认。
func (dpapiBox) Available() (bool, error) { return true, nil }

func (dpapiBox) Encrypt(plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return nil, errDPAPIEmptyPlaintext
	}
	input := blobFromBytes(plaintext)
	var output dataBlob
	ret, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&input)),
		0, // szDataDescr：不写描述，避免把主机/账户信息写进密文头部
		0, // pOptionalEntropy
		0, // pvReserved
		0, // pPromptStruct
		uintptr(cryptProtectUIForbidden),
		uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(plaintext)
	if ret == 0 {
		return nil, fmt.Errorf("%w: CryptProtectData: %v", errDPAPICallFailed, callErr)
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(output.data))) }()
	blob := bytesFromBlob(output)
	if len(blob) == 0 {
		return nil, fmt.Errorf("%w: CryptProtectData 返回空密文", errDPAPICallFailed)
	}
	return blob, nil
}

func (dpapiBox) Decrypt(blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, errSecretBoxDecrypt
	}
	input := blobFromBytes(blob)
	var output dataBlob
	ret, _, callErr := procCryptUnprotect.Call(
		uintptr(unsafe.Pointer(&input)),
		0,
		0,
		0,
		0,
		uintptr(cryptProtectUIForbidden),
		uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(blob)
	if ret == 0 {
		// 不带底层错误内容返回给调用方，避免把 DPAPI 细节写进前端错误串。
		_ = callErr
		return nil, errSecretBoxDecrypt
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(output.data))) }()
	plain := bytesFromBlob(output)
	if len(plain) == 0 {
		return nil, errSecretBoxDecrypt
	}
	return plain, nil
}
