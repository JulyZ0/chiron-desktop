package stack

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// 这条测试钉住 P8-1 重构最重要的行为保证：
// 旧布局（`<userData>/local/runtimes/python/<ver>/<root>/...`）里已经装好的运行时，
// 转调 internal/runtime 之后仍然**直接命中复用**，不会因为换了实现就重下一次。
//
// 判定方式很硬：URL 指向一个必然连不上的地址。只要它没有报错、返回了已存在的
// 入口路径，就说明根本没走下载分支。
func TestEnsureRuntimePythonReusesLegacyLayout(t *testing.T) {
	userData := t.TempDir()
	const version = "3.12.9"
	const entry = "cpython-3.12.9-windows-x86_64-none/python.exe"

	// 预置旧布局的“已安装”状态
	installed := RuntimePythonExe(userData, RuntimePythonManifest{Version: version, Entry: entry})
	writeFile(t, installed, "MZ")

	manifest := RuntimePythonManifest{
		Version:  version,
		Platform: "windows-x86_64",
		// 不可达地址：复用分支不该访问它
		URL:    "http://127.0.0.1:1/should-not-be-fetched.zip",
		SHA256: strings.Repeat("0", 64),
		Entry:  entry,
	}

	got, err := EnsureRuntimePython(context.Background(), EnsureRuntimePythonOptions{
		UserDataDir: userData,
		Manifest:    manifest,
	})
	if err != nil {
		t.Fatalf("已安装时应当直接复用，实际报错：%v", err)
	}
	if got != installed {
		t.Fatalf("应当返回已存在的入口：%q ≠ %q", got, installed)
	}
	// 目录里不该多出 staging 残留
	staging, _ := filepath.Glob(filepath.Join(RuntimePythonRoot(userData), ".staging-*"))
	if len(staging) != 0 {
		t.Fatalf("复用时不该留下 staging：%v", staging)
	}
}
