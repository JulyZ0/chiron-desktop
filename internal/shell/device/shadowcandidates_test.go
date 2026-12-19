package device

import (
	"path/filepath"
	"testing"
)

// 规范化前后写法不同时必须两个都试。
//
// 守的是一个真实 CI 失败：Windows CI 上 t.TempDir() 返回 8.3 短名
// （C:\Users\RUNNER~1\...），而解析拿到的是展开后的长名；ShadowWorktree 用
// SafeComponent(root) 做目录名，两种写法算出的目录不同，于是"明明有影子却说没有"。
func TestShadowRootCandidatesCoversBothSpellings(t *testing.T) {
	canonical := filepath.Join("C:", "Users", "runneradmin", "AppData", "Local", "Temp", "proj")
	raw := filepath.Join("C:", "Users", "RUNNER~1", "AppData", "Local", "Temp", "proj")

	candidates := shadowRootCandidates(canonical, raw)
	if len(candidates) != 2 {
		t.Fatalf("候选数量 = %d，期望 2（规范名 + 原样名）", len(candidates))
	}
	if candidates[0] != canonical {
		t.Fatalf("首个候选应是规范名，实际 %q", candidates[0])
	}
	if candidates[1] != raw {
		t.Fatalf("第二个候选应是原样名，实际 %q", candidates[1])
	}
}

// 写法一致时不要产生重复候选（否则每个影子目录要白查一遍）。
func TestShadowRootCandidatesNoDuplicate(t *testing.T) {
	root := filepath.Join("C:", "tmp", "proj")
	candidates := shadowRootCandidates(root, root)
	if len(candidates) != 1 {
		t.Fatalf("候选 = %v，期望只有 1 个", candidates)
	}
}

// 调用方没给根时只保留规范名，且不 panic。
func TestShadowRootCandidatesWithoutRaw(t *testing.T) {
	root := filepath.Join("C:", "tmp", "proj")
	if got := shadowRootCandidates(root, ""); len(got) != 1 || got[0] != root {
		t.Fatalf("候选 = %v", got)
	}
	if got := shadowRootCandidates(root, "   "); len(got) != 1 {
		t.Fatalf("空白原样名不该产生候选：%v", got)
	}
}

// 尾部分隔符属于同一种写法，Clean 之后不该被当成新候选。
func TestShadowRootCandidatesIgnoresTrailingSeparator(t *testing.T) {
	root := filepath.Join("C:", "tmp", "proj")
	candidates := shadowRootCandidates(root, root+string(filepath.Separator))
	if len(candidates) != 1 {
		t.Fatalf("候选 = %v，期望 1 个", candidates)
	}
}
