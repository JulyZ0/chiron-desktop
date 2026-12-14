package ops

import "testing"

// 构建版本带 git describe 后缀时也必须能正确比较。
//
// 这正是"应用无法正确检测更新"的根因：不做归一化时有两种假结论——
//  1. 整段解析失败 → CompareVersions 走"任一侧失败返回 0"的宽松口径 → 永远判已是最新；
//  2. 把 `2-g4acab446` 当 prerelease → 脏构建永远"比自己的 tag 还旧"。
func TestParseSemverNormalizesDescribeSuffix(t *testing.T) {
	const current = "V0.261214.01-2-g4acab446-dirty"

	parsed := ParseSemver(current)
	if !parsed.OK {
		t.Fatalf("带 describe 后缀的构建版本必须可解析：%+v", parsed)
	}
	if parsed.Major != 0 || parsed.Minor != 261214 || parsed.Patch != 1 {
		t.Fatalf("主次修订解析错误：%+v", parsed)
	}
	if len(parsed.Prerelease) != 0 {
		t.Fatalf("describe 后缀不该被当成 prerelease：%v", parsed.Prerelease)
	}

	// 与自己的 tag 比较必须相等：否则每次检查都会"发现更新"。
	if got := CompareVersions("V0.261214.01", current); got != 0 {
		t.Fatalf("与自己的 tag 比较应为 0，实际 %d", got)
	}
	// 更高的发布版必须能识别出来。
	if got := CompareVersions("V0.261214.02", current); got <= 0 {
		t.Fatalf("更高版本必须判为更新，实际 %d", got)
	}
	// 更低的发布版不能被误判成更新。
	if got := CompareVersions("V0.261213.99", current); got >= 0 {
		t.Fatalf("更低版本不该判为更新，实际 %d", got)
	}
}
