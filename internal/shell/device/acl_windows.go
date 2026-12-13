//go:build windows

package device

// acl_windows.go 是 data-dir-acl.cjs 的 Windows 执行侧。
//
// 与源实现相比做了两处结构性修正（A1 的修复，主控已决策）：
//
//  1. **读 DACL 不走文本**：用 GetNamedSecurityInfoW 拿安全描述符，再逐条 GetAce
//     取 ACE，用 ConvertSidToStringSidW 把主体换成 SID 字符串（纯 ASCII）。
//     源实现在 data-dir-acl.cjs:137/153 用 UTF-8 解码 icacls 的 OEM 代码页输出，
//     中文用户名必乱码 → 账户自己被判成非授权主体 → `/remove:g <乱码>` 必失败
//     → acl-residual → 敏感闸门永久关闭。
//  2. **写也走 SID**：`icacls <dir> /grant:r *S-1-5-...:(OI)(CI)F` 与
//     `/remove:g *S-1-5-...`，icacls 支持 `*<SID>` 形式，因此连入参都不依赖名字。
//
// 保留的东西：icacls 仍是「写」的唯一手段（grant/remove），语义、权限串与源实现一致；
// 文本路径降级为 API 失败时的诊断回退，回退时按 CP_OEMCP 解码（decodeConsoleOEM），
// 不再硬编码 GBK。

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

// ── Win32 绑定（只用到这几个） ──────────────────────────────────────────────

var (
	modadvapi32 = syscall.NewLazyDLL("advapi32.dll")
	modkernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetNamedSecurityInfoW  = modadvapi32.NewProc("GetNamedSecurityInfoW")
	procGetAclInformation      = modadvapi32.NewProc("GetAclInformation")
	procGetAce                 = modadvapi32.NewProc("GetAce")
	procConvertSidToStringSidW = modadvapi32.NewProc("ConvertSidToStringSidW")
	procConvertStringSidToSidW = modadvapi32.NewProc("ConvertStringSidToSidW")
	procLookupAccountSidW      = modadvapi32.NewProc("LookupAccountSidW")

	procLocalFree           = modkernel32.NewProc("LocalFree")
	procMultiByteToWideChar = modkernel32.NewProc("MultiByteToWideChar")
	procWideCharToMultiByte = modkernel32.NewProc("WideCharToMultiByte")
)

const (
	seFileObject            = 1
	daclSecurityInformation = 0x00000004
	aclSizeInformationClass = 2
	cpOEM                   = 1
	inheritedAceFlag        = 0x10
	objectInheritAceFlag    = 0x01
	containerInheritAceFlag = 0x02
	inheritOnlyAceFlag      = 0x08
	aceTypeAccessAllowed    = 0
	aceTypeAccessDenied     = 1
	aceTypeAccessAllowedObj = 5
	aceTypeAccessDeniedObj  = 6
	maxACEsToWalk           = 4096
	// maxOEMBuffer 是解码缓冲的上限，防止畸形长度把内存拉爆。
	maxOEMBuffer = 1 << 20
	// maxSIDStringLen 是 SID 字符串与账户名的读取上界（SID 文本最长 184 字节）。
	maxSIDStringLen = 256
)

type aclSizeInformation struct {
	AceCount      uint32
	AclBytesInUse uint32
	AclBytesFree  uint32
}

// ── 当前身份 ────────────────────────────────────────────────────────────────

// currentUserSID 用进程令牌取当前用户 SID（`S-1-5-21-...`），拿不到返回空串。
//
// 走 syscall.Token 而不是自己开进程再调 API：这是标准库已封装好的同一份数据，
// 少一次 DLL 调用也就少一处出错面。
func currentUserSID() string {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return ""
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return ""
	}
	// syscall.SID.String() 返回 (string, error)：畸形 SID 会给错，这里按「拿不到」处理。
	sid, err := user.User.Sid.String()
	if err != nil {
		return ""
	}
	return sid
}

// currentIdentity 组装「我是谁」：名称用于报告，SID 用于判定。
func currentIdentity() auditIdentity {
	return auditIdentity{Account: currentAccount(), SID: currentUserSID()}
}

// ── OEM 代码页 ──────────────────────────────────────────────────────────────

// decodeConsoleOEM 把控制台 OEM 代码页的字节解成 UTF-8（MultiByteToWideChar + CP_OEMCP）。
//
// 为什么需要它：icacls 这类控制台程序把输出写成系统 OEM 代码页（中文环境是 936），
// 而 Go 字符串是 UTF-8。直接把字节当 UTF-8 会得到一串 U+FFFD，后续任何名字比较
// 都必然失败 —— 这正是 A1 的成因。
func decodeConsoleOEM(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	need, _, _ := procMultiByteToWideChar.Call(
		uintptr(cpOEM), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)),
		0, 0,
	)
	if need == 0 || int(need) > maxOEMBuffer {
		// 解不出来就原样返回：宁可报告里难看，也不丢内容。
		return string(raw)
	}
	wide := make([]uint16, int(need))
	if _, _, err := procMultiByteToWideChar.Call(
		uintptr(cpOEM), 0,
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)),
		uintptr(unsafe.Pointer(&wide[0])), uintptr(len(wide)),
	); err != nil && err.Error() != "The operation completed successfully." {
		return string(raw)
	}
	return syscall.UTF16ToString(wide)
}

// encodeConsoleOEM 是 decodeConsoleOEM 的逆过程（测试与排障用）。
func encodeConsoleOEM(text string) []byte {
	if text == "" {
		return nil
	}
	wide, err := syscall.UTF16FromString(text)
	if err != nil || len(wide) <= 1 {
		return nil
	}
	wide = wide[:len(wide)-1] // 去掉 UTF16FromString 补的 NUL
	need, _, _ := procWideCharToMultiByte.Call(
		uintptr(cpOEM), 0,
		uintptr(unsafe.Pointer(&wide[0])), uintptr(len(wide)),
		0, 0, 0, 0,
	)
	if need == 0 {
		return nil
	}
	buf := make([]byte, int(need))
	if _, _, err := procWideCharToMultiByte.Call(
		uintptr(cpOEM), 0,
		uintptr(unsafe.Pointer(&wide[0])), uintptr(len(wide)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
		0, 0,
	); err != nil && err.Error() != "The operation completed successfully." {
		return nil
	}
	return buf
}

// ── 读 DACL ─────────────────────────────────────────────────────────────────

// errNullDACL 表示对象是「NULL DACL」—— 等于 Everyone 完全控制，必须当失败处理。
var errNullDACL = errors.New("acl: null dacl")

// readDACL 用 GetNamedSecurityInfoW + GetAce 读出目录 DACL，每条 ACE 带 SID 字符串。
//
// 只读 DACL_SECURITY_INFORMATION：不碰 owner、不碰 SACL（底线：保留所有者与 SACL）。
func readDACL(path string) ([]ace, error) {
	namePtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var descriptor unsafe.Pointer
	var dacl unsafe.Pointer
	status, _, _ := procGetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(seFileObject),
		uintptr(daclSecurityInformation),
		0, 0,
		uintptr(unsafe.Pointer(&dacl)),
		0,
		uintptr(unsafe.Pointer(&descriptor)),
	)
	if status != 0 {
		return nil, fmt.Errorf("acl: GetNamedSecurityInfo(%s) failed: %d", path, status)
	}
	if descriptor != nil {
		defer func() { _, _, _ = procLocalFree.Call(uintptr(descriptor)) }()
	}
	if dacl == nil {
		return nil, errNullDACL
	}

	var info aclSizeInformation
	ok, _, _ := procGetAclInformation.Call(
		uintptr(dacl),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
		uintptr(aclSizeInformationClass),
	)
	if ok == 0 {
		return nil, errors.New("acl: GetAclInformation failed")
	}
	if info.AceCount > maxACEsToWalk {
		return nil, fmt.Errorf("acl: too many aces: %d", info.AceCount)
	}

	out := make([]ace, 0, info.AceCount)
	for index := uint32(0); index < info.AceCount; index++ {
		var acePtr unsafe.Pointer
		if got, _, _ := procGetAce.Call(uintptr(dacl), uintptr(index), uintptr(unsafe.Pointer(&acePtr))); got == 0 {
			continue
		}
		if entry, ok := readACE(acePtr); ok {
			out = append(out, entry)
		}
	}
	return out, nil
}

// readACE 解析单条 ACE 的头、权限掩码与 SID。
//
// 只认 DACL 里的四种类型（allowed / denied 的普通与 object 形式）；
// SACL 类型（audit / mandatory label / resource attribute）不会被 DACL 返回，直接跳过。
func readACE(ptr unsafe.Pointer) (ace, bool) {
	if ptr == nil {
		return ace{}, false
	}
	header := unsafe.Slice((*byte)(ptr), 4)
	aceType := header[0]
	aceFlags := header[1]
	aceSize := *(*uint16)(unsafe.Pointer(&header[2]))
	if aceSize < 8 {
		return ace{}, false
	}
	body := unsafe.Slice((*byte)(ptr), int(aceSize))

	sidOffset := 0
	deny := false
	switch aceType {
	case aceTypeAccessAllowed:
		sidOffset = 8
	case aceTypeAccessDenied:
		sidOffset = 8
		deny = true
	case aceTypeAccessAllowedObj, aceTypeAccessDeniedObj:
		// OBJECT ACE：Mask(4) + Flags(4) + 可选的两个 GUID(16+16)，SID 在其后。
		if len(body) < 12 {
			return ace{}, false
		}
		flags := *(*uint32)(unsafe.Pointer(&body[8]))
		sidOffset = 12
		if flags&1 != 0 { // ACE_OBJECT_TYPE_PRESENT
			sidOffset += 16
		}
		if flags&2 != 0 { // ACE_INHERITED_OBJECT_TYPE_PRESENT
			sidOffset += 16
		}
		deny = aceType == aceTypeAccessDeniedObj
	default:
		return ace{}, false
	}
	if sidOffset+8 > int(aceSize) {
		return ace{}, false
	}

	mask := *(*uint32)(unsafe.Pointer(&body[4]))
	sid := sidToString(unsafe.Add(ptr, sidOffset))
	if sid == "" {
		return ace{}, false
	}
	return ace{
		SID:       sid,
		Principal: accountNameForSID(sid),
		Perms:     describeACL(aceType, aceFlags, mask),
		Inherited: aceFlags&inheritedAceFlag != 0,
		Deny:      deny,
		Mask:      mask,
	}, true
}

// sidToString 对应 ConvertSidToStringSidW：SID → `S-1-5-21-...`（ASCII）。
func sidToString(sidPtr unsafe.Pointer) string {
	var textPtr *uint16
	ok, _, _ := procConvertSidToStringSidW.Call(
		uintptr(sidPtr),
		uintptr(unsafe.Pointer(&textPtr)),
	)
	if ok == 0 || textPtr == nil {
		return ""
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(unsafe.Pointer(textPtr))) }()
	return utf16PtrToString(textPtr, maxSIDStringLen)
}

// utf16PtrToString 把 NUL 结尾的宽字符串转成 Go 字符串（有上界，不读越界）。
func utf16PtrToString(p *uint16, limit int) string {
	if p == nil || limit <= 0 {
		return ""
	}
	buf := unsafe.Slice(p, limit)
	for index, unit := range buf {
		if unit == 0 {
			return syscall.UTF16ToString(buf[:index])
		}
	}
	return syscall.UTF16ToString(buf)
}

// accountNameForSID 对应 LookupAccountSid：SID → `DOMAIN\user`（UTF-16 直接转字符串，
// 不经过任何代码页）。查不到（孤儿 SID）就回 SID 本身，报告里仍然可读。
func accountNameForSID(sid string) string {
	sidPtr, err := syscall.UTF16PtrFromString(sid)
	if err != nil {
		return sid
	}
	// 先转回二进制 SID 再查名：LookupAccountSid 要的是 PSID，不是字符串。
	var binarySID unsafe.Pointer
	if ok, _, _ := procConvertStringSidToSidW.Call(uintptr(unsafe.Pointer(sidPtr)), uintptr(unsafe.Pointer(&binarySID))); ok == 0 || binarySID == nil {
		return sid
	}
	defer func() { _, _, _ = procLocalFree.Call(uintptr(binarySID)) }()

	var nameLen, domainLen uint32
	var use uint32
	_, _, _ = procLookupAccountSidW.Call(
		0,
		uintptr(binarySID),
		0, uintptr(unsafe.Pointer(&nameLen)),
		0, uintptr(unsafe.Pointer(&domainLen)),
		uintptr(unsafe.Pointer(&use)),
	)
	if nameLen == 0 {
		return sid
	}
	nameBuf := make([]uint16, nameLen+1)
	domainBuf := make([]uint16, domainLen+1)
	ok, _, _ := procLookupAccountSidW.Call(
		0,
		uintptr(binarySID),
		uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(unsafe.Pointer(&nameLen)),
		uintptr(unsafe.Pointer(&domainBuf[0])), uintptr(unsafe.Pointer(&domainLen)),
		uintptr(unsafe.Pointer(&use)),
	)
	if ok == 0 {
		return sid
	}
	name := syscall.UTF16ToString(nameBuf)
	domain := syscall.UTF16ToString(domainBuf)
	if domain == "" {
		return name
	}
	return domain + `\` + name
}

// describeACL 拼出与 icacls 同款的权限串，供报告展示（不影响判定）。
func describeACL(aceType byte, flags uint8, mask uint32) string {
	var out strings.Builder
	if aceType == aceTypeAccessDenied || aceType == aceTypeAccessDeniedObj {
		out.WriteString("(DENY)")
	}
	if flags&objectInheritAceFlag != 0 {
		out.WriteString("(OI)")
	}
	if flags&containerInheritAceFlag != 0 {
		out.WriteString("(CI)")
	}
	if flags&inheritOnlyAceFlag != 0 {
		out.WriteString("(IO)")
	}
	if flags&inheritedAceFlag != 0 {
		out.WriteString("(I)")
	}
	out.WriteString(maskToPerms(mask))
	return out.String()
}

// maskToPerms 把访问掩码映射成 icacls 的短权限串。
func maskToPerms(mask uint32) string {
	const (
		fileAllAccess = 0x001F01FF
		fileGenericRX = 0x001200A9
		fileGenericRW = 0x0012019F
		fileModify    = 0x001301BF
	)
	switch {
	case mask&fileAllAccess == fileAllAccess:
		return "(F)"
	case mask&fileModify == fileModify:
		return "(M)"
	case mask&fileGenericRW == fileGenericRW:
		return "(RW)"
	case mask&fileGenericRX == fileGenericRX:
		return "(RX)"
	}
	return fmt.Sprintf("(0x%08X)", mask)
}

// ── icacls（只负责写） ──────────────────────────────────────────────────────

// runIcacls 是默认的 icacls 执行器，返回**原始字节**（不在这里当 UTF-8 解码）。
//
// 需要读文本的地方自己调 decodeConsoleOEM：把编码决策留在真正知道来源的那一层。
func runIcacls(file string, args []string) (string, error) {
	// #nosec G204 —— file 恒为 "icacls"，args 已做过引号/换行检查。
	cmd := exec.Command(file, args...)
	// icacls 是控制台程序：桌面壳没有控制台，不隐藏就会闪一个终端窗口。
	hideConsoleWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := decodeConsoleOEM(stderr.Bytes())
		if trimmed := strings.TrimSpace(detail); trimmed != "" {
			return stdout.String(), fmt.Errorf("%v: %s", err, trimmed)
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

// daclSource 把「怎么读 DACL」收在一起：默认走 API，失败退回 icacls 文本（诊断用）。
type daclSource struct {
	read func(path string) ([]ace, error)
	exec icaclsExec
}

// readACEs 返回目录的 ACE 列表与来源标记（"api" / "icacls"）。
//
// API 失败时退到 icacls 文本（诊断用）；如果回退也拿不到 ACE，就把 API 的原始错误
// 交出去 —— 否则「读失败」会被伪装成「审计为空」，排障时看不出真正原因。
func readACEs(dir string, src daclSource) ([]ace, string, error) {
	var apiErr error
	if src.read != nil {
		aces, err := src.read(dir)
		if err == nil && len(aces) > 0 {
			return aces, "api", nil
		}
		apiErr = err
		if err == errNullDACL {
			return nil, "api", errNullDACL
		}
	}
	if src.exec == nil {
		if apiErr != nil {
			return nil, "", apiErr
		}
		return nil, "", errors.New("acl: no dacl source available")
	}
	output, err := src.exec("icacls", []string{dir})
	if err != nil {
		if apiErr != nil {
			return nil, "", apiErr
		}
		return nil, "", err
	}
	// icacls 的输出是系统 OEM 代码页；这里显式解码，不再把字节当 UTF-8。
	aces := parseIcaclsAcl(decodeConsoleOEM([]byte(output)), dir)
	if len(aces) == 0 && apiErr != nil {
		return nil, "icacls", apiErr
	}
	return aces, "icacls", nil
}

// principalSpec 生成 icacls 能理解的主体写法：有 SID 就用 `*S-1-5-...`（与系统语言无关）。
func principalSpec(id auditIdentity, account string) string {
	if sid := strings.TrimSpace(id.SID); sid != "" {
		return "*" + sid
	}
	return strings.TrimSpace(account)
}

// buildIcaclsArgsFor 是 buildIcaclsArgs 的 SID 版本：授予当前用户与 SYSTEM 完全控制。
func buildIcaclsArgsFor(dir, account string, id auditIdentity) []string {
	grants := make([]string, 0, 2)
	if who := principalSpec(id, account); who != "" {
		grants = append(grants, who)
	}
	grants = append(grants, "*"+sidLocalSystem)
	args := make([]string, 0, 1+2*len(grants))
	args = append(args, dir)
	for _, who := range grants {
		args = append(args, "/grant:r", who+":"+ownerGrant)
	}
	return args
}

// hardenDataDirPlatform 是 Windows 分支的 hardenDataDir 主体。
func hardenDataDirPlatform(opts HardenOptions, dir string) HardeningResult {
	identity := currentIdentity()
	if opts.Identity != nil {
		identity = *opts.Identity
	}
	account := strings.TrimSpace(opts.Account)
	if opts.Account == "" {
		account = identity.Account
	}
	if account == "" && identity.SID == "" {
		return HardeningResult{Skipped: true, Reason: "no-account"}
	}
	if strings.ContainsAny(account, "\"\r\n") {
		return HardeningResult{Skipped: true, Reason: "unsafe-account"}
	}

	exec := opts.Exec
	if exec == nil {
		exec = runIcacls
	}
	reader := opts.ReadDACL
	if reader == nil {
		reader = readDACL
	}
	source := daclSource{read: reader, exec: exec}

	if _, err := exec("icacls", buildIcaclsArgsFor(dir, account, identity)); err != nil {
		return HardeningResult{Reason: "icacls-failed: " + err.Error()}
	}
	if !opts.Audit {
		return HardeningResult{OK: true}
	}

	aces, via, err := readACEs(dir, source)
	if err != nil {
		if err == errNullDACL {
			return HardeningResult{Reason: "acl-null-dacl"}
		}
		return HardeningResult{Reason: "acl-audit-failed: " + err.Error()}
	}
	if len(aces) == 0 {
		return HardeningResult{Reason: "acl-audit-empty"}
	}

	first := auditAces(aces, identity, opts.AllowedExtra)
	if len(first.offenders) == 0 {
		return HardeningResult{OK: true, DACL: summaryOf(aces, first, nil, via)}
	}

	for _, entry := range first.offenders {
		// 只删显式授权项：deny 与继承项在 auditAces 里已被分到 preserved / inherited。
		// 主体优先用 SID，避免任何名字/代码页问题（A1 的第二半）。
		target := principalSpec(auditIdentity{SID: entry.SID}, entry.Principal)
		if target == "" {
			continue
		}
		if _, err := exec("icacls", []string{dir, "/remove:g", target}); err != nil {
			// 单条失败不中断：以复核结果为准，与源实现的空 catch 等价。
			continue
		}
	}

	after, viaAfter, err := readACEs(dir, source)
	if err != nil {
		return HardeningResult{Reason: "acl-reaudit-failed: " + err.Error()}
	}
	second := auditAces(after, identity, opts.AllowedExtra)
	if len(second.offenders) > 0 {
		reason := "acl-residual"
		if second.undecodable {
			// 只在「既没有 SID、名字又不是合法 UTF-8」时出现。SID 审计修好之后
			// 这条路不该再被触发；留着是为了让回退路径的故障可诊断。
			reason = "acl-residual-encoding"
		}
		return HardeningResult{Reason: reason, DACL: summaryOf(after, second, second.offenders, viaAfter)}
	}
	return HardeningResult{OK: true, DACL: summaryOf(after, second, nil, viaAfter)}
}

// summaryOf 拼出对外报告；via 记录本次审计走的是 API 还是 icacls 回退。
func summaryOf(aces []ace, audit aceAudit, residual []ace, via string) *DACLSummary {
	summary := &DACLSummary{
		Platform:      "windows",
		Source:        via,
		Entries:       describeDacl(aces),
		Inherited:     describeDacl(audit.inherited),
		DenyPreserved: describeDacl(audit.preserved),
	}
	if len(residual) > 0 {
		summary.Residual = describeDacl(residual)
	}
	return summary
}
