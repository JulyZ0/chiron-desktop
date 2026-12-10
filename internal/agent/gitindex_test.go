package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// initGitRepo 建一个临时 git 仓库（测试用）。
func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "test"},
	} {
		command := exec.Command("git", args...)
		command.Dir = dir
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v %s", args, err, out)
		}
	}
	return dir
}

func TestIsValidIndexMode(t *testing.T) {
	for _, good := range []string{"stage", "reset", "STAGE", "  reset  "} {
		if !IsValidIndexMode(good) {
			t.Fatalf("%q 应当合法", good)
		}
	}
	for _, bad := range []string{"", "add", "commit", "st age"} {
		if IsValidIndexMode(bad) {
			t.Fatalf("%q 不该合法", bad)
		}
	}
}

func TestSafePatchDirName(t *testing.T) {
	if got := safePatchDirName("cp-1_abc"); got != "cp-1_abc" {
		t.Fatalf("合法字符不该改：%s", got)
	}
	// 路径穿越字符必须被清掉。
	for _, bad := range []string{"../etc", "a/b", "a\\b", "..", "a b"} {
		got := safePatchDirName(bad)
		if got == "" {
			continue // 全被清掉是可接受的（PutIndexPatch 会写进根目录）
		}
		if got == ".." || got != filepath.Base(got) {
			t.Fatalf("%q → %q 仍然可能穿越", bad, got)
		}
	}
}

func TestPutAndGetIndexPatch(t *testing.T) {
	patchRoot := t.TempDir()
	content := []byte("diff --git a/x b/x\n")

	sha, err := PutIndexPatch(patchRoot, "cp-1", content)
	if err != nil {
		t.Fatalf("写补丁失败：%v", err)
	}
	if len(sha) != 64 {
		t.Fatalf("摘要长度不对：%s", sha)
	}
	// 同内容去重。
	again, err := PutIndexPatch(patchRoot, "cp-1", content)
	if err != nil || again != sha {
		t.Fatalf("同内容应当同摘要：%s vs %s (%v)", sha, again, err)
	}

	got := GetIndexPatch(patchRoot, "cp-1", sha)
	if string(got) != string(content) {
		t.Fatalf("读回来的内容不对：%q", got)
	}

	// 空补丁不写、摘要为空。
	if sha, err := PutIndexPatch(patchRoot, "cp-1", nil); err != nil || sha != "" {
		t.Fatalf("空补丁应当返回空摘要：%q %v", sha, err)
	}
}

func TestGetIndexPatchRejects(t *testing.T) {
	patchRoot := t.TempDir()
	if data := GetIndexPatch(patchRoot, "cp-1", "not-a-sha"); data != nil {
		t.Fatal("非 64 位十六进制摘要应当拒绝")
	}
	if data := GetIndexPatch(patchRoot, "cp-1", "../../etc/passwd"); data != nil {
		t.Fatal("路径穿越应当拒绝")
	}
	missing := "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	if data := GetIndexPatch(patchRoot, "cp-1", missing); data != nil {
		t.Fatal("不存在的补丁应当返回 nil")
	}
}

func TestCleanIndexPaths(t *testing.T) {
	got := cleanIndexPaths([]string{"a", " b ", "", "a", "  "})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("应当去空去重保序：%v", got)
	}
	if got := cleanIndexPaths(nil); got != nil {
		t.Fatalf("nil 应当 nil：%v", got)
	}
}

func TestApplyIndexActionStageAndReset(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git 可执行文件")
	}
	repo := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}

	done, failed := ApplyIndexAction(repo, IndexModeStage, []string{"a.txt"})
	if len(failed) != 0 || len(done) != 1 || done[0] != "a.txt" {
		t.Fatalf("stage 失败：%v %v", done, failed)
	}
	// 暂存后补丁应当非空。
	patch, err := GitIndexPatch(repo, []string{"a.txt"})
	if err != nil {
		t.Fatalf("取补丁失败：%v", err)
	}
	if len(patch) == 0 {
		t.Fatal("暂存后补丁不该为空")
	}

	// reset 之后再取补丁应当为空。
	done, failed = ApplyIndexAction(repo, IndexModeReset, []string{"a.txt"})
	if len(failed) != 0 || len(done) != 1 {
		t.Fatalf("reset 失败：%v %v", done, failed)
	}
	patch, err = GitIndexPatch(repo, []string{"a.txt"})
	if err != nil {
		t.Fatalf("取补丁失败：%v", err)
	}
	if len(patch) != 0 {
		t.Fatalf("撤出索引后补丁应当为空：%q", patch)
	}
}

func TestGitIndexPatchEmptyPaths(t *testing.T) {
	patch, err := GitIndexPatch(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("空路径不该报错：%v", err)
	}
	if patch != nil {
		t.Fatalf("空路径应当返回 nil：%q", patch)
	}
}

func TestApplyIndexActionUnknownMode(t *testing.T) {
	_, failed := ApplyIndexAction(t.TempDir(), "add", []string{"a.txt"})
	if len(failed) != 1 {
		t.Fatalf("未知模式应当失败：%v", failed)
	}
}

func TestIndexResultDict(t *testing.T) {
	result := IndexResult{
		Mode: IndexModeStage, Done: []string{"a"},
		Failed: []IndexActionFailure{{Path: "b", Error: "boom"}},
		Patch:  []byte("p"), PatchSHA: "abc",
	}
	dict := result.Dict()
	for _, key := range []string{
		"ok", "mode", "done", "failed", "patch_bytes", "patch_truncated", "patch_sha", "patch_text",
	} {
		if _, ok := dict[key]; !ok {
			t.Fatalf("缺字段 %s：%+v", key, dict)
		}
	}
	if dict["ok"] != false {
		t.Fatalf("有失败时 ok 应当 false：%+v", dict)
	}
	if dict["patch_text"] != "p" {
		t.Fatalf("未截断时应当带文本：%+v", dict["patch_text"])
	}

	// 截断时不带文本（避免把半截 diff 当完整补丁展示）。
	truncated := IndexResult{Mode: IndexModeStage, Patch: []byte("p"), PatchTruncated: true}
	dict = truncated.Dict()
	if dict["patch_text"] != "" {
		t.Fatalf("截断时不该带文本：%+v", dict["patch_text"])
	}
	if dict["ok"] != true {
		t.Fatalf("没有失败时 ok 应当 true：%+v", dict)
	}
}
