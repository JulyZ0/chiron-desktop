package runtime

import (
	"errors"
	"path/filepath"
	"testing"
)

// P8-3b：位置不变量 L1–L3。

func TestValidateNoShadowOverlapRejectsNestedRuntime(t *testing.T) {
	base := t.TempDir()
	// 运行时根在影子根**里面** → 必须拒绝（这是最危险的一种配置）
	shadow := filepath.Join(base, "shadow", "ws")
	layout := NewLayout(shadow)
	err := ValidateNoShadowOverlap(layout, shadow)
	if !errors.Is(err, ErrLayoutOverlap) {
		t.Fatalf("运行时落在影子根内必须报错：%v", err)
	}

	// 影子根在运行时根里面 → 也必须拒绝
	layout2 := NewLayout(base)
	nestedShadow := filepath.Join(layout2.Root(), "shadow")
	if err := ValidateNoShadowOverlap(layout2, nestedShadow); !errors.Is(err, ErrLayoutOverlap) {
		t.Fatalf("影子根落在运行时内必须报错：%v", err)
	}
}

func TestValidateNoShadowOverlapAllowsSiblings(t *testing.T) {
	base := t.TempDir()
	// 正常布局：<userData>/local/runtimes 与 <userData>/shadow 是兄弟
	layout := NewLayout(filepath.Join(base, "local"))
	if err := ValidateNoShadowOverlap(layout, filepath.Join(base, "shadow")); err != nil {
		t.Fatalf("兄弟目录应当通过：%v", err)
	}
	// 空影子根（未启用影子模式）→ 不做检查
	if err := ValidateNoShadowOverlap(layout, ""); err != nil {
		t.Fatalf("空影子根应当通过：%v", err)
	}
}

func TestIsProtectedFromReclaim(t *testing.T) {
	base := t.TempDir()
	layout := NewLayout(filepath.Join(base, "local"))

	if !IsProtectedFromReclaim(layout, filepath.Join(layout.Root(), "python", "3.12.9")) {
		t.Fatal("运行时目录必须受保护（L3）")
	}
	if !IsProtectedFromReclaim(layout, filepath.Join(layout.EnvRoot(), "python", "ws", "key")) {
		t.Fatal("env 目录必须受保护（L3）")
	}
	if IsProtectedFromReclaim(layout, filepath.Join(base, "shadow", "ws", "src")) {
		t.Fatal("影子工作区内的文件不该受保护（它本来就该被回收）")
	}
	// 前缀相同的兄弟目录不能被误判为受保护
	if IsProtectedFromReclaim(layout, layout.Root()+"-copy") {
		t.Fatal("`runtimes-copy` 不是运行时目录")
	}
}

func TestEnvDirUnderShadow(t *testing.T) {
	base := t.TempDir()
	layout := NewLayout(filepath.Join(base, "local"))
	shadow := filepath.Join(base, "shadow", "ws")

	if err := layout.EnvDirUnderShadow(shadow, "python", "ws-1", "k"); err != nil {
		t.Fatalf("正常 env 目录应当通过：%v", err)
	}

	// 把 prefix 指到影子根内 → env 目录也随之落进去
	badLayout := NewLayout(shadow)
	if err := badLayout.EnvDirUnderShadow(shadow, "python", "ws-1", "k"); err == nil {
		t.Fatal("env 落在影子根内必须报错")
	}
	// 未知 kind 报错
	if err := layout.EnvDirUnderShadow(shadow, "ruby", "ws-1", "k"); err == nil {
		t.Fatal("未知 kind 必须报错")
	}
}

func TestStagingIsSameVolume(t *testing.T) {
	if !StagingIsSameVolume(`C:\a`, `C:\b`) {
		t.Fatal("同盘应当为 true")
	}
	if !StagingIsSameVolume(`c:\a`, `C:\b`) {
		t.Fatal("卷名大小写不敏感")
	}
	if StagingIsSameVolume(`C:\a`, `D:\b`) {
		t.Fatal("跨盘应当为 false（rename 会退化）")
	}
	// 无法解析卷名时按同盘处理（交给 rename 自己报错）
	if !StagingIsSameVolume(`relative`, `C:\b`) {
		t.Fatal("无法解析时应当放行")
	}
}
