package brand

import "testing"

// 品牌标识必须稳定：改名会让老用户的数据目录失联。
func TestBrandIdentifiersAreStable(t *testing.T) {
	cases := map[string]string{
		"AppName":                 "Chiron",
		"RepoSlug":                "JulyZ0/chiron-desktop",
		"UserDataDirName":         "Chiron",
		"PlatformUserDataDirName": "gh_JulyZ0_chiron",
	}
	if AppName != cases["AppName"] {
		t.Fatalf("AppName = %q", AppName)
	}
	if RepoSlug != cases["RepoSlug"] {
		t.Fatalf("RepoSlug = %q", RepoSlug)
	}
	if UserDataDirName != cases["UserDataDirName"] {
		t.Fatalf("UserDataDirName = %q", UserDataDirName)
	}
	if PlatformUserDataDirName != cases["PlatformUserDataDirName"] {
		t.Fatalf("PlatformUserDataDirName = %q", PlatformUserDataDirName)
	}
}

// 历史目录名必须保留，否则 wipe 找不到旧数据。
func TestLegacyDirNamesPresent(t *testing.T) {
	if len(LegacyUserDataDirNames) == 0 {
		t.Fatal("历史目录名列表不该为空")
	}
	for _, name := range LegacyUserDataDirNames {
		if name == "" {
			t.Fatal("历史目录名不该有空串")
		}
		if name == PlatformUserDataDirName {
			t.Fatalf("历史目录名与平台目录名重复：%s", name)
		}
	}
}
