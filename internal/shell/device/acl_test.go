package device

// acl_test.go 覆盖 data-dir-acl.cjs 的判定逻辑（可移植部分）。
//
// A1 修复后，判定的主依据是 SID：这里钉住「SID 命中即合规、名字乱码也不影响」，
// Windows 专属的 API/OEM 部分见 acl_windows_test.go。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleAcl = "C:\\Users\\me\\AppData\\Roaming\\gh_JulyZ0_chiron DOMAIN\\me:(OI)(CI)(F)\r\n" +
	"                                                NT AUTHORITY\\SYSTEM:(OI)(CI)(F)\r\n" +
	"                                                CREATOR OWNER:(OI)(CI)(IO)(F)\r\n" +
	"                                                BUILTIN\\Administrators:(I)(OI)(CI)(F)\r\n" +
	"                                                Everyone:(DENY)(F)\r\n" +
	"                                                BUILTIN\\Users:(OI)(CI)(R)\r\n"

func TestParseIcaclsAcl(t *testing.T) {
	dir := `C:\Users\me\AppData\Roaming\gh_JulyZ0_chiron`
	aces := parseIcaclsAcl(sampleAcl, dir)
	if len(aces) != 6 {
		t.Fatalf("解析出 %d 条 ACE，期望 6 条：%+v", len(aces), aces)
	}
	if aces[0].Principal != `DOMAIN\me` {
		t.Fatalf("首行必须剥掉目录前缀，得到 %q", aces[0].Principal)
	}
	if aces[0].Inherited || aces[0].Deny {
		t.Fatalf("首行不应带 I/DENY 标记：%+v", aces[0])
	}
	if !aces[3].Inherited {
		t.Fatalf("Administrators 那条应当被识别为继承项：%+v", aces[3])
	}
	if !aces[4].Deny {
		t.Fatalf("Everyone 那条应当被识别为 deny：%+v", aces[4])
	}
	if perms := aces[2].Perms; perms != "(OI)(CI)(IO)(F)" {
		t.Fatalf("权限串=%q", perms)
	}

	// 空文本与无权限串的行都必须产出空结果，不能 panic。
	if got := parseIcaclsAcl("", dir); len(got) != 0 {
		t.Fatalf("空输入应返回空切片，得到 %+v", got)
	}
	if got := parseIcaclsAcl("成功处理 0 个文件", dir); len(got) != 0 {
		t.Fatalf("统计行不该被当成 ACE，得到 %+v", got)
	}
}

// 文本回退路径的分类（名字比对）。
func TestAuditAcesClassifiesByName(t *testing.T) {
	aces := parseIcaclsAcl(sampleAcl, `C:\Users\me\AppData\Roaming\gh_JulyZ0_chiron`)
	audit := auditAces(aces, auditIdentity{Account: `DOMAIN\me`}, nil)

	if len(audit.offenders) != 1 || audit.offenders[0].Principal != `BUILTIN\Users` {
		t.Fatalf("offenders=%+v，期望只有 BUILTIN\\Users", audit.offenders)
	}
	if len(audit.preserved) != 1 || audit.preserved[0].Principal != "Everyone" {
		t.Fatalf("deny 条目必须被保留并单列，preserved=%+v", audit.preserved)
	}
	if len(audit.inherited) != 1 || audit.inherited[0].Principal != `BUILTIN\Administrators` {
		t.Fatalf("继承条目必须单列，inherited=%+v", audit.inherited)
	}

	// 账户名只给用户名（无域）时，`DOMAIN\me` 也应视为同一主体。
	for _, entry := range auditAces(aces, auditIdentity{Account: "me"}, nil).offenders {
		if entry.Principal == `DOMAIN\me` {
			t.Fatal("同名不同域的账户必须被认成自己")
		}
	}
	if len(auditAces(aces[:3], auditIdentity{Account: `DOMAIN\me`}, nil).offenders) != 0 {
		t.Fatal("前三行不应产生 offender")
	}
}

// A1 的核心断言：SID 命中即合规 —— 即使主体名字是乱码（中文用户名下 icacls 的旧症状）。
func TestAuditAcesTrustsSIDOverName(t *testing.T) {
	const userSID = "S-1-5-21-111-222-333-1001"
	// 用 GBK 字节直接当名字：这正是源实现「按 UTF-8 解码 icacls 输出」得到的乱码。
	garbled := string([]byte{0xD5, 0xC5, 0xC8, 0xFD})
	aces := []ace{
		{SID: userSID, Principal: garbled, Perms: "(OI)(CI)(F)"},
		{SID: "S-1-5-18", Principal: "NT AUTHORITY\\SYSTEM", Perms: "(OI)(CI)(F)"},
		{SID: "S-1-3-0", Principal: "CREATOR OWNER", Perms: "(OI)(CI)(IO)(F)"},
		{SID: "S-1-5-32-544", Principal: "BUILTIN\\Administrators", Perms: "(I)(OI)(CI)(F)", Inherited: true},
		{SID: "S-1-1-0", Principal: "Everyone", Perms: "(DENY)(F)", Deny: true},
	}
	audit := auditAces(aces, auditIdentity{Account: "", SID: userSID}, nil)
	if len(audit.offenders) != 0 {
		t.Fatalf("SID 命中时不该有 offender（A1 的回归点）：%+v", audit.offenders)
	}
	if audit.undecodable {
		t.Fatal("SID 路径不该标记 undecodable")
	}
	if len(audit.preserved) != 1 || len(audit.inherited) != 1 {
		t.Fatalf("deny/继承 分类不对：%+v", audit)
	}

	// 换个 SID 就不是自己了。
	foreign := auditAces(aces, auditIdentity{Account: "", SID: "S-1-5-21-999-888"}, nil)
	if len(foreign.offenders) != 1 || foreign.offenders[0].SID != userSID {
		t.Fatalf("SID 不同必须判成非授权主体：%+v", foreign.offenders)
	}

	// 账户名完全缺失（只有 SID）也必须能判定 —— 这正是「不依赖名字」的证明。
	if len(auditAces(aces, auditIdentity{SID: userSID}, nil).offenders) != 0 {
		t.Fatal("只给 SID 时也必须认出自己")
	}

	// allowedExtra 支持 SID 形式。
	extra := auditAces([]ace{{SID: "S-1-5-32-573", Principal: "x"}},
		auditIdentity{SID: userSID}, []string{"S-1-5-32-573"})
	if len(extra.offenders) != 0 {
		t.Fatalf("allowedExtra 里的 SID 必须生效：%+v", extra.offenders)
	}
}

func TestMaskPrincipal(t *testing.T) {
	cases := [][2]string{
		{"", "***"},
		{`DOMAIN\alice`, `D***\a***e`},
		{`DOMAIN\ab`, `D***\a***`},
		{`DOMAIN\a`, `D***\***`},
		{`S-1-5-21-1111`, "S-1-5-***"},
		// 形如 SID 但过短的输入不能越界取下标（源实现用正则 `^S-\d`，这里同样只看三字节）。
		{"S-", "S***"},
		{"S", "***"},
		// 源实现按 code unit 切：两字名只保留首字（`张***`），这里按 rune 切，结果一致。
		{"张三", "张***"},
		{"张三丰", "张***丰"},
	}
	for _, c := range cases {
		if got := maskPrincipal(c[0]); got != c[1] {
			t.Errorf("maskPrincipal(%q)=%q，期望 %q", c[0], got, c[1])
		}
	}
}

// ACL 修复的准入条件：严格位于允许根内部。
func TestHardenDataDirScope(t *testing.T) {
	base := t.TempDir()
	inside := filepath.Join(base, "data")

	cases := []struct {
		name, dir, base, reason string
	}{
		{"空", "", base, "empty-dir"},
		{"相对", "relative/dir", base, "not-absolute"},
		{"UNC", `\\server\share`, base, "unc-dir"},
		{"允许根本身", base, base, "allowed-root-itself"},
		{"允许根外", t.TempDir(), base, "outside-allowed-root"},
	}
	for _, c := range cases {
		got := hardenDataDir(HardenOptions{Dir: c.dir, Base: c.base, Account: `DOMAIN\me`})
		if got.OK {
			t.Errorf("%s：不应通过，得到 %+v", c.name, got)
			continue
		}
		if got.Reason != c.reason {
			t.Errorf("%s：reason=%q，期望 %q", c.name, got.Reason, c.reason)
		}
	}

	// 允许根外不许留下任何目录（连 mkdir 都不该发生）。
	outside := filepath.Join(t.TempDir(), "should-not-exist")
	if got := hardenDataDir(HardenOptions{Dir: outside, Base: base, Account: `DOMAIN\me`}); got.OK {
		t.Fatalf("允许根外必须拒绝：%+v", got)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("被拒绝的目录不该被创建")
	}

	// 允许根内部的目录必须能走到平台层：用一个必然失败的执行器确认到了那一步。
	failing := func(string, []string) (string, error) { return "", os.ErrPermission }
	got := hardenDataDir(HardenOptions{Dir: inside, Base: base, Account: `DOMAIN\me`, Exec: failing})
	if got.OK || !strings.HasPrefix(got.Reason, "icacls-failed") {
		t.Fatalf("允许根内部应当进到平台层，得到 %+v", got)
	}
}

func TestSummarizeDacl(t *testing.T) {
	if got := summarizeDacl(HardeningResult{}); got != "dacl=<none>" {
		t.Fatalf("得到 %q", got)
	}
	got := summarizeDacl(HardeningResult{DACL: &DACLSummary{
		Entries:  []DACLEntry{{Principal: "a"}},
		Residual: []DACLEntry{{Principal: "B***\\U***s"}},
	}})
	if got != "dacl=(entries=1 residual=1 residual_principals=B***\\U***s)" {
		t.Fatalf("得到 %q", got)
	}
}
