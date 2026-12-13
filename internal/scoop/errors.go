// Package scoop 管理内置 Scoop：初始化、安装/卸载应用、解析 manifest、
// 生成 PATH 目录，以及缓存/压缩维护。
//
// 设计边界（见 docs/scoop-depsManager.md）：
//   - Scoop 本体与 bucket 都放在私有根 <dataDir>\scoop，不碰用户环境；
//   - 不依赖 scoop 的 shims：PATH 由 manifest 的 bin 解析出来，多版本可并存；
//   - 状态以磁盘为准：安装完成后读 apps\<app>\<version>\manifest.json；
//   - 失败显式：结构化错误码 + 可执行的原因，不用泛化错误掩盖。
package scoop

import (
	"errors"
	"fmt"
	"strings"

	runtimepkg "github.com/JulyZ0/chiron-desktop/internal/runtime"
)

// 结构化错误码：API 层直接映射，不拼字符串。
var (
	ErrNotBootstrapped       = errors.New("scoop.not_bootstrapped")
	ErrVendorMissing         = errors.New("scoop.vendor_missing")
	ErrManifestUntrusted     = errors.New("scoop.manifest_untrusted")
	ErrScriptRequiresConfirm = errors.New("scoop.script_requires_confirm")
	ErrInUse                 = errors.New("scoop.in_use")
	ErrLocked                = errors.New("scoop.locked")
	ErrInstallFailed         = errors.New("scoop.install_failed")
	ErrAppNotFound           = errors.New("scoop.app_not_found")
	ErrBucketNotAllowed      = errors.New("scoop.bucket_not_allowed")
	ErrNoStore               = errors.New("scoop.store_unavailable")
)

// ScriptRequiresError 携带 manifest 预览，API 可以直接返回给确认弹窗。
type ScriptRequiresError struct {
	Preview Preview
}

func (e *ScriptRequiresError) Error() string {
	return ErrScriptRequiresConfirm.Error() + ": " + e.Preview.App
}

func (e *ScriptRequiresError) Unwrap() error { return ErrScriptRequiresConfirm }

// InUseError 携带仍引用该应用的作用域列表，API 直接返回给 UI。
//
// Venvs 非空表示拒绝原因是仍有 Python venv 引用这个 base（runtime_venvs）：
// 直接删掉 base 会让所有 venv 的 pyvenv.cfg 悬空，用户下次运行 python
// 只会看到 init_fs_encoding 一类的底层错误，根本看不出根因。
type InUseError struct {
	App     string
	Version string
	Scopes  []runtimepkg.Scope
	Venvs   []runtimepkg.Venv
}

func (e *InUseError) Error() string {
	scopes := make([]string, 0, len(e.Scopes))
	for _, scope := range e.Scopes {
		scopes = append(scopes, scope.Kind+"/"+scope.ID)
	}
	target := e.App
	if e.Version != "" {
		target += "@" + e.Version
	}
	if len(e.Venvs) > 0 {
		return fmt.Sprintf("%s: %s 仍被 %d 个 venv 引用（%s）；先重建或删除这些 workspace 的 venv",
			ErrInUse, target, len(e.Venvs), strings.Join(scopes, ", "))
	}
	return fmt.Sprintf("%s: %s 仍被 %d 个作用域绑定：%s",
		ErrInUse, target, len(e.Scopes), strings.Join(scopes, ", "))
}

func (e *InUseError) Unwrap() error { return ErrInUse }

// PartialInstallError 表示 scoop 已把应用装到磁盘，但登记 runtime_installs
// 失败（例如数据库暂时不可用）。磁盘状态仍能被 Apps() 扫描到，可通过
// Service.SyncAll 重建登记，因此不能把它当成普通安装失败丢掉上下文。
type PartialInstallError struct {
	App     string
	Version string
	Err     error
}

func (e *PartialInstallError) Error() string {
	target := e.App
	if e.Version != "" {
		target += "@" + e.Version
	}
	return fmt.Sprintf("%s: %s 已安装到磁盘，但未登记到运行时表：%v；请在 Scoop 管理页点「扫描磁盘重建登记」修复",
		ErrInstallFailed, target, e.Err)
}

func (e *PartialInstallError) Unwrap() error { return e.Err }
