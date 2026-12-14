package scoop

import "testing"

func TestLoadEmbedded(t *testing.T) {
	buckets, err := Load()
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(buckets) != 4 {
		t.Fatalf("bucket 数量 = %d，期望 4（官方四个）", len(buckets))
	}
}

// 顺序与地址必须与既有实现一致：白名单同时是一条安全约束。
func TestBucketsMatchKnownValues(t *testing.T) {
	buckets, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []Bucket{
		{Name: "main", URL: "https://github.com/ScoopInstaller/Main"},
		{Name: "versions", URL: "https://github.com/ScoopInstaller/Versions"},
		{Name: "java", URL: "https://github.com/ScoopInstaller/Java"},
		{Name: "extras", URL: "https://github.com/ScoopInstaller/Extras"},
	}
	for index := range want {
		if buckets[index] != want[index] {
			t.Fatalf("第 %d 项 = %+v，期望 %+v", index, buckets[index], want[index])
		}
	}
}

func TestParseRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"没有 buckets": "[other]\nx = 1\n",
		"url 非绝对":    "[buckets.x]\nurl = \"/relative\"\n",
		"缺少 url":     "[buckets.x]\n",
		"重复定义":       "[buckets.x]\nurl = \"https://a/b\"\n[buckets.x]\nurl = \"https://a/c\"\n",
	}
	for name, data := range cases {
		if _, err := Parse([]byte(data)); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}
