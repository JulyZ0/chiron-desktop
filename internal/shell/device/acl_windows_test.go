//go:build windows

package device

// acl_windows_test.go 覆盖 A1 的修复面：
//   - SID 级 DACL 读取（GetNamedSecurityInfo + GetAce）；
//   - OEM 代码页解码（中文用户名不再是乱码）；
//   - 中文账户 + 乱码显示名下，收口通过、闸门能打开。

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
)

// 当前进程令牌确实能给出 SID（A1 修复的前提）。
func TestCurrentUserSID(t *testing.T) {
	sid := currentUserSID()
	if sid == "" {
		t.Fatal("拿不到当前用户 SID")
	}
	if !looksLikeSID(sid) {
		t.Fatalf("SID 形状不对：%q", sid)
	}
	if !strings.HasPrefix(sid, "S-1-") {
		t.Fatalf("SID 前缀不对：%q", sid)
	}
	identity := currentIdentity()
	if identity.SID != sid {
		t.Fatalf("currentIdentity 的 SID 与 currentUserSID 不一致：%q vs %q", identity.SID, sid)
	}
}

// 真实目录的 DACL 能被读出来，并且里面一定有当前用户 SID（只读，不改 ACL）。
func TestReadDACLRealDirectory(t *testing.T) {
	dir := t.TempDir()
	aces, err := readDACL(dir)
	if err != nil {
		t.Fatalf("readDACL(%s): %v", dir, err)
	}
	if len(aces) == 0 {
		t.Fatal("临时目录的 DACL 不该为空")
	}
	userSID := strings.ToUpper(currentUserSID())
	found := false
	for _, entry := range aces {
		if entry.SID == "" {
			t.Fatalf("API 路径必须给出 SID：%+v", entry)
		}
		if !looksLikeSID(entry.SID) {
			t.Fatalf("SID 形状不对：%+v", entry)
		}
		if strings.ToUpper(entry.SID) == userSID {
			found = true
			if entry.Principal == "" {
				t.Fatalf("主体显示名必须填上（SID 或名字）：%+v", entry)
			}
		}
		if entry.Perms == "" {
			t.Fatalf("权限串必须填上：%+v", entry)
		}
	}
	if !found {
		t.Fatalf("DACL 里没有当前用户 SID %s：%+v", userSID, aces)
	}

	// 这一轮不允许出现「靠名字才认出来」的情况：SID 必须齐备。
	if _, err := readDACL(dir + `\does-not-exist`); err == nil {
		t.Fatal("不存在的路径必须返回错误")
	}
}

// OEM 解码：GBK 字节（中文环境）必须解成中文，而不是一串 U+FFFD。
func TestDecodeConsoleOEM(t *testing.T) {
	// 「张三」在 CP936 下的字节；OEM 代码页是 936 时断言精确结果。
	const sample = "张三"
	encoded := encodeConsoleOEM(sample)
	// 采样字符在非 936 的 OEM 代码页（如英文 runner 的 CP437）会被编码成
	// `?`。这时没有可验证的 OEM 往返语义，跳过；但解码器本身坏掉时
	// encoded 仍是 GBK 字节，不会命中这个分支。
	if len(encoded) == 0 || strings.ContainsRune(string(encoded), '?') {
		t.Skip("当前 OEM 代码页无法表示该字符串")
	}
	decoded := decodeConsoleOEM(encoded)
	if decoded != sample {
		t.Fatalf("OEM 往返失败：%q → % x → %q", sample, encoded, decoded)
	}
	t.Logf("当前 OEM 代码页下 %q = % x，解码回来 = %q", sample, encoded, decoded)
	if strings.ContainsRune(decoded, '\uFFFD') {
		t.Fatal("解码结果里出现替换字符，说明没走 OEM 代码页")
	}

	// 直接喂 GBK 字节：在 936 环境必须得到「张三」，其他代码页至少不能崩。
	gbk := []byte{0xD5, 0xC5, 0xC8, 0xFD}
	if got := decodeConsoleOEM(gbk); got == "" {
		t.Fatal("GBK 字节解出空串")
	} else if encodedSample := encodeConsoleOEM(sample); len(encodedSample) == 4 &&
		encodedSample[0] == 0xD5 {
		if got != sample {
			t.Fatalf("GBK 字节应解成 %q，实际 %q", sample, got)
		}
	}

	// ASCII 必须原样；空输入必须是空串；非法序列不许 panic。
	if got := decodeConsoleOEM([]byte("NT AUTHORITY\\SYSTEM")); got != "NT AUTHORITY\\SYSTEM" {
		t.Fatalf("ASCII 被改坏了：%q", got)
	}
	if got := decodeConsoleOEM(nil); got != "" {
		t.Fatalf("空输入应回空串，得到 %q", got)
	}
	if got := decodeConsoleOEM([]byte{0x81, 0x40, 0xFF, 0xFE}); got == "" {
		t.Fatal("畸形字节也必须返回内容（不丢数据）")
	}
}

// 授予参数用 SID 形式，且不含切继承 / 删 deny / 改所有者。
func TestBuildIcaclsArgsUsesSID(t *testing.T) {
	const userSID = "S-1-5-21-111-222-333-1001"
	args := buildIcaclsArgsFor(`C:\data`, `DOMAIN\me`, auditIdentity{Account: `DOMAIN\me`, SID: userSID})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"/grant:r *" + userSID + ":(OI)(CI)F",
		"/grant:r *" + sidLocalSystem + ":(OI)(CI)F",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少 %q：%s", want, joined)
		}
	}
	for _, forbidden := range []string{"/inheritance:r", "/inheritance:e", "/remove:d", "/setowner", "/setintegritylevel", "/audit"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("不应下发 %q：%s", forbidden, joined)
		}
	}
	if strings.Contains(joined, `DOMAIN\me`) {
		t.Fatalf("有 SID 时不该把名字交给 icacls：%s", joined)
	}

	// 没有 SID 时退回名字（与源实现一致），SYSTEM 仍用 SID 写法。
	fallback := strings.Join(buildIcaclsArgsFor(`C:\data`, `DOMAIN\me`, auditIdentity{Account: `DOMAIN\me`}), " ")
	if !strings.Contains(fallback, `/grant:r DOMAIN\me:(OI)(CI)F`) {
		t.Fatalf("无 SID 时应退回名字：%s", fallback)
	}
	// 名字与 SID 都没有：只授予 SYSTEM。
	onlySystem := strings.Join(buildIcaclsArgsFor(`C:\data`, "", auditIdentity{}), " ")
	if strings.Count(onlySystem, "/grant:r") != 1 || !strings.Contains(onlySystem, sidLocalSystem) {
		t.Fatalf("应只授予 SYSTEM：%s", onlySystem)
	}
}

// 中文账户 + 乱码显示名：审计必须通过（这就是 A1 的验收点）。
func TestHardenDataDirChineseAccount(t *testing.T) {
	userSID := currentUserSID()
	if userSID == "" {
		t.Skip("拿不到当前用户 SID")
	}
	base := t.TempDir()
	dir := base + `\data`

	// 模拟「名字是 GBK 字节、被当 UTF-8 用」的乱码主体 —— 源实现里就是这样比错的。
	garbled := string([]byte{0xD5, 0xC5, 0xC8, 0xFD})
	var calls [][]string
	exec := func(_ string, args []string) (string, error) {
		calls = append(calls, append([]string{}, args...))
		if len(args) == 2 && args[1] == "/remove:g" {
			t.Fatalf("中文账户下不该有任何 /remove:g：%v", args)
		}
		return "", nil
	}
	started := false
	read := func(string) ([]ace, error) {
		started = true
		return []ace{
			{SID: userSID, Principal: garbled, Perms: "(OI)(CI)(F)"},
			{SID: sidLocalSystem, Principal: `NT AUTHORITY\SYSTEM`, Perms: "(OI)(CI)(F)"},
			{SID: sidCreatorOwner, Principal: "CREATOR OWNER", Perms: "(OI)(CI)(IO)(F)"},
			{SID: sidAdministrators, Principal: `BUILTIN\Administrators`, Perms: "(I)(OI)(CI)(F)", Inherited: true},
		}, nil
	}

	got := hardenDataDir(HardenOptions{
		Dir:      dir,
		Base:     base,
		Account:  `WORKGROUP\` + garbled, // 账户名本身也是乱码：源实现就是这么崩的
		Audit:    true,
		Exec:     exec,
		ReadDACL: read,
		Identity: &auditIdentity{Account: `WORKGROUP\` + garbled, SID: userSID},
	})
	if !started {
		t.Fatal("审计没有走 DACL 读取器")
	}
	if !got.OK {
		t.Fatalf("中文账户下收口必须通过（A1 的验收点），得到 %+v reason=%q", got, got.Reason)
	}
	if got.DACL == nil || got.DACL.Source != "api" {
		t.Fatalf("审计来源应为 api：%+v", got.DACL)
	}
	if len(got.DACL.Residual) != 0 {
		t.Fatalf("不该有残余：%+v", got.DACL.Residual)
	}
	if len(got.DACL.DenyPreserved) != 0 || len(got.DACL.Inherited) != 1 {
		t.Fatalf("分类不对：%+v", got.DACL)
	}
	// 第一条调用是授予，且带 SID。
	if len(calls) == 0 || !strings.Contains(strings.Join(calls[0], " "), "*"+userSID) {
		t.Fatalf("授予应当带 SID：%v", calls)
	}

	// 同上，但换成一个只给 SID、完全不给账户名的身份：同样必须通过。
	calls = nil
	got = hardenDataDir(HardenOptions{
		Dir: dir, Base: base, Account: " ", Audit: true, Exec: exec, ReadDACL: read,
		Identity: &auditIdentity{SID: userSID},
	})
	if !got.OK {
		t.Fatalf("只给 SID 时也必须通过：%+v", got)
	}
}

// 端到端：真实 icacls + 真实 DACL 读取，在中文 Windows 上收口通过并打开闸门。
func TestServiceStartupOpensGateWithRealACL(t *testing.T) {
	base := t.TempDir()
	dir := base + `\data`

	svc := New(Options{
		UserDataDir: dir,
		Hardener: func(opts HardenOptions) HardeningResult {
			// 用真实执行器与真实 DACL 读取，只把允许根收到临时基目录。
			opts.Base = base
			opts.Audit = true
			return hardenDataDir(opts)
		},
	})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	<-svc.HardenCompleted()
	state := secure.GateStatus()
	if !state.Allowed {
		t.Fatalf("真实 ACL 收口后闸门必须打开（中文账户下也要能开）：%+v", state)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("收口目录不存在：%v", err)
	}
}

// 残余与失败路径：注入读 DACL 让非授权项删不掉。
func TestHardenDataDirResidualFails(t *testing.T) {
	const userSID = "S-1-5-21-111-222-333-1001"
	const foreignSID = "S-1-5-21-999-888-777-1002"
	base := t.TempDir()
	dir := base + `\data`

	exec := func(_ string, args []string) (string, error) {
		if len(args) == 3 && args[1] == "/remove:g" {
			return "", os.ErrPermission
		}
		return "", nil
	}
	read := func(string) ([]ace, error) {
		return []ace{
			{SID: userSID, Principal: `DOMAIN\me`, Perms: "(OI)(CI)(F)"},
			{SID: foreignSID, Principal: `BUILTIN\Users`, Perms: "(OI)(CI)(R)"},
		}, nil
	}

	got := hardenDataDir(HardenOptions{
		Dir: dir, Base: base, Audit: true, Exec: exec, ReadDACL: read,
		Identity: &auditIdentity{Account: `DOMAIN\me`, SID: userSID},
	})
	if got.OK {
		t.Fatalf("残余未清时不能返回成功：%+v", got)
	}
	if got.Reason != "acl-residual" {
		t.Fatalf("reason=%q，期望 acl-residual", got.Reason)
	}
	if got.DACL == nil || len(got.DACL.Residual) != 1 {
		t.Fatalf("残余必须带出来：%+v", got.DACL)
	}
	if got.DACL.Residual[0].Principal == "" {
		t.Fatal("残余主体必须脱敏输出")
	}
}

// 授予失败、NULL DACL、无账户三种失败必须分别是 icacls-failed / acl-null-dacl / no-account。
func TestHardenDataDirFailureModes(t *testing.T) {
	base := t.TempDir()
	dir := base + `\data`
	const userSID = "S-1-5-21-111-222-333-1001"
	identity := &auditIdentity{Account: `DOMAIN\me`, SID: userSID}

	failing := func(string, []string) (string, error) { return "", os.ErrPermission }
	got := hardenDataDir(HardenOptions{Dir: dir, Base: base, Identity: identity, Exec: failing})
	if got.OK || !strings.HasPrefix(got.Reason, "icacls-failed") {
		t.Fatalf("得到 %+v", got)
	}

	okExec := func(string, []string) (string, error) { return "", nil }
	nullDACL := hardenDataDir(HardenOptions{
		Dir: dir, Base: base, Identity: identity, Audit: true, Exec: okExec,
		ReadDACL: func(string) ([]ace, error) { return nil, errNullDACL },
	})
	if nullDACL.OK || nullDACL.Reason != "acl-null-dacl" {
		t.Fatalf("NULL DACL 必须失败：%+v", nullDACL)
	}

	noAccount := hardenDataDir(HardenOptions{
		Dir: dir, Base: base, Identity: &auditIdentity{}, Exec: failing,
	})
	if !noAccount.Skipped || noAccount.Reason != "no-account" {
		t.Fatalf("得到 %+v", noAccount)
	}

	unsafeAccount := hardenDataDir(HardenOptions{
		Dir: dir, Base: base, Account: "a\"b", Identity: identity, Exec: failing,
	})
	if !unsafeAccount.Skipped || unsafeAccount.Reason != "unsafe-account" {
		t.Fatalf("得到 %+v", unsafeAccount)
	}

	// 读 DACL 失败要能区分「读失败」与「有残余」。
	readFails := hardenDataDir(HardenOptions{
		Dir: dir, Base: base, Identity: identity, Audit: true, Exec: okExec,
		ReadDACL: func(string) ([]ace, error) { return nil, errors.New("boom") },
	})
	if readFails.OK || !strings.HasPrefix(readFails.Reason, "acl-audit-failed") {
		t.Fatalf("得到 %+v", readFails)
	}
}
