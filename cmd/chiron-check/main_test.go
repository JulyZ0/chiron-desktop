package main

import (
	"bytes"
	"strings"
	"testing"
)

// 这组用例钉住的是 2026-12 的那次 CI 事故：
// package-windows.ps1 含中文却没有 BOM，本地 pwsh 7 跑得好好的，
// CI 用 `powershell -File`（Windows PowerShell 5.1）按 ANSI 解码，
// 直接吐出一屏乱码 token 的解析错误，安装包没产出。
func TestBomVerdict(t *testing.T) {
	chinese := []byte("# 装配 Windows 安装包\n")
	withBOM := func(body []byte) []byte {
		return append(append([]byte{}, utf8BOM...), body...)
	}

	cases := []struct {
		name       string
		path       string
		raw        []byte
		wantIssue  bool
		wantInBody string
	}{
		{
			name:       "ps1 含中文且有 BOM：合规",
			path:       "cmd/chiron-desktop/scripts/package-windows.ps1",
			raw:        withBOM(chinese),
			wantIssue:  false,
			wantInBody: "装配",
		},
		{
			name:      "ps1 含中文但无 BOM：必须报错（CI 事故原形）",
			path:      "cmd/chiron-desktop/scripts/package-windows.ps1",
			raw:       chinese,
			wantIssue: true,
		},
		{
			name:       "ps1 纯 ASCII 无 BOM：合规",
			path:       "scripts/ascii-only.ps1",
			raw:        []byte("Write-Output 'ok'\n"),
			wantIssue:  false,
			wantInBody: "Write-Output",
		},
		{
			name:      "nsi 含中文但无 BOM：必须报错",
			path:      "cmd/chiron-desktop/build/installer.nsi",
			raw:       chinese,
			wantIssue: true,
		},
		{
			name:       "nsi 含中文且有 BOM：合规",
			path:       "cmd/chiron-desktop/build/installer.nsi",
			raw:        withBOM(chinese),
			wantIssue:  false,
			wantInBody: "装配",
		},
		{
			name:      "非脚本类型带 BOM：必须报错",
			path:      "internal/id/snowflake.go",
			raw:       withBOM([]byte("package id\n")),
			wantIssue: true,
		},
		{
			name:       "非脚本类型无 BOM：合规",
			path:       "internal/id/snowflake.go",
			raw:        []byte("package id\n"),
			wantIssue:  false,
			wantInBody: "package id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problem, body := bomVerdict(tc.path, tc.raw)
			if got := problem != ""; got != tc.wantIssue {
				t.Fatalf("problem=%q，期望有问题=%v", problem, tc.wantIssue)
			}
			if !tc.wantIssue && tc.wantInBody != "" && !bytes.Contains(body, []byte(tc.wantInBody)) {
				t.Fatalf("返回正文缺少 %q，实际=%q", tc.wantInBody, body)
			}
			// 无论判定结果如何，返回的正文都不能再带 BOM，
			// 否则下游的 NUL / UTF-8 校验会看到多余字节。
			if bytes.HasPrefix(body, utf8BOM) {
				t.Fatalf("返回正文仍带 BOM")
			}
		})
	}
}

// 报错文本要能让人一眼知道怎么办，不能只说"编码不对"。
func TestBomVerdictMessageIsActionable(t *testing.T) {
	_, _ = bomVerdict("x.go", []byte{0xEF, 0xBB, 0xBF, 'h'})
	problem, _ := bomVerdict("x.go", []byte{0xEF, 0xBB, 0xBF, 'h'})
	if !strings.Contains(problem, "BOM") {
		t.Fatalf("报错未提到 BOM：%q", problem)
	}

	problem, _ = bomVerdict("x.ps1", []byte("# 中文\n"))
	for _, want := range []string{"BOM", "5.1", "ANSI"} {
		if !strings.Contains(problem, want) {
			t.Fatalf("报错缺少关键信息 %q：%q", want, problem)
		}
	}
}
