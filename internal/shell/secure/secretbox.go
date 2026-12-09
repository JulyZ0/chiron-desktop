// secretbox.go 定义「凭据怎么加密落盘」的抽象。
//
// 源实现用的是 Electron safeStorage（Windows 上就是用户作用域 DPAPI）。Go 侧不降级：
// 落盘永远是 DPAPI 密文，没有明文分支、没有「加密不可用就写明文」的兜底。
// 平台实现见 secretbox_windows.go / secretbox_other.go。
package secure

import (
	"errors"
	"sync"
)

// errSecretBoxUnavailable 对应源实现 reason='encryption-unavailable'。
var errSecretBoxUnavailable = errors.New("secure: 系统加密存储不可用")

// errSecretBoxDecrypt 表示密文读不出来（换用户、换机器、被外部破坏）。
var errSecretBoxDecrypt = errors.New("secure: 凭据解密失败")

// secretBox 是 safeStorage 的最小等价面：可用性探测 + 对称加解密。
type secretBox interface {
	// Available 对应 safeStorage.isAsyncEncryptionAvailable()。探测失败返回 error。
	Available() (bool, error)
	// Encrypt 对应 safeStorage.encryptStringAsync。
	Encrypt(plaintext []byte) ([]byte, error)
	// Decrypt 对应 safeStorage.decryptStringAsync。失败必须返回 error，
	// 不能返回空明文冒充成功。
	Decrypt(blob []byte) ([]byte, error)
}

// probeSecretBox 做一次性可用性探测并缓存结果。
//
// 源实现直接信任 safeStorage.isAsyncEncryptionAvailable()；这里多走一次真实的
// 加密-解密往返，因为「API 说可用但实际抛错」时必须落到加密不可用，而不是写失败。
type probeSecretBox struct {
	once  sync.Once
	ok    bool
	probe error
}

func (p *probeSecretBox) probeOnce(box secretBox) bool {
	p.once.Do(func() {
		if box == nil {
			p.probe = errSecretBoxUnavailable
			return
		}
		available, err := box.Available()
		if err != nil {
			p.probe = err
			return
		}
		if !available {
			p.probe = errSecretBoxUnavailable
			return
		}
		blob, err := box.Encrypt([]byte("chiron-probe"))
		if err != nil || len(blob) == 0 {
			if err == nil {
				err = errSecretBoxUnavailable
			}
			p.probe = err
			return
		}
		plain, err := box.Decrypt(blob)
		if err != nil || string(plain) != "chiron-probe" {
			if err == nil {
				err = errSecretBoxDecrypt
			}
			p.probe = err
			return
		}
		p.ok = true
	})
	return p.ok
}
