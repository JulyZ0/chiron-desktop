package stack

import (
	"context"
	"strings"
	"testing"
)

// 这组测试钉住"Python 引导器已不再是默认路径"：
// 有内置 PG/Redis 时必须走 native；缺失时回退要**被允许**且**被记录**。

func TestLauncherAllowedDefaultsOn(t *testing.T) {
	t.Setenv(AllowLauncherEnv, "")
	if !launcherAllowed() {
		t.Fatal("默认允许回退（存量资源环境仍需它）")
	}
	for _, off := range []string{"0", "false", "NO", "off"} {
		t.Setenv(AllowLauncherEnv, off)
		if launcherAllowed() {
			t.Fatalf("%q 应当禁止回退", off)
		}
	}
}

func TestLocalStackPathRecorded(t *testing.T) {
	s := &Stack{}
	if got := s.LocalStackPath(); got != "" {
		t.Fatalf("初始应当为空：%q", got)
	}
	s.setLocalStackPath(LocalStackPathNative)
	if got := s.LocalStackPath(); got != LocalStackPathNative {
		t.Fatalf("应当记录 native：%q", got)
	}
	s.setLocalStackPath(LocalStackPathLauncher)
	if got := s.LocalStackPath(); got != LocalStackPathLauncher {
		t.Fatalf("应当记录 launcher：%q", got)
	}
}

func TestStartLocalStackRefusesLauncherWhenForbidden(t *testing.T) {
	// 资源目录里没有 pg/redis → 不会走 native；开关禁止回退 → 必须报错，
	// 且错误里点名开关与缺什么（不能只报"启动失败"）。
	t.Setenv(AllowLauncherEnv, "0")
	s := &Stack{opt: Options{ResourcesDir: t.TempDir()}}
	_, err := s.startLocalStack(context.Background())
	if err == nil {
		t.Fatal("禁止回退时必须报错")
	}
	message := err.Error()
	if !strings.Contains(message, AllowLauncherEnv) {
		t.Fatalf("错误应当点名开关：%s", message)
	}
	if !strings.Contains(message, "PostgreSQL") || !strings.Contains(message, "Redis") {
		t.Fatalf("错误应当说明缺什么：%s", message)
	}
	if s.LocalStackPath() != "" {
		t.Fatalf("报错时不该记录路径：%q", s.LocalStackPath())
	}
}

func TestStartLocalStackPrefersNativeWhenBinariesPresent(t *testing.T) {
	// 造一个"内置 PG/Redis 都在"的资源目录。
	// PG 侧要求 initdb / postgres / pg_ctl / pg_isready **四个都齐**，
	// 少一个就会被判为不可用（这条约束由 LocalPGBinaries 保证）。
	resources := t.TempDir()
	for _, exe := range []string{"initdb.exe", "postgres.exe", "pg_ctl.exe", "pg_isready.exe"} {
		writeFile(t, resources+"/pg/bin/"+exe, "")
	}
	writeFile(t, resources+"/redis/redis-server.exe", "")
	s := &Stack{opt: Options{ResourcesDir: resources}}
	if !s.useNativeLocalStack() {
		t.Fatal("内置 PG/Redis 都在时必须选 native（不碰 Python 引导器）")
	}
}
