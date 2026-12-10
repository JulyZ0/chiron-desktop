package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func writeProjectFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectPythonFromVersionFile(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, filePythonVersion, "3.12.9\n")
	items := DetectRequirements(root)
	if len(items) != 1 {
		t.Fatalf("应当探测到一条：%+v", items)
	}
	if items[0].Kind != KindPython || items[0].Constraint != "3.12.9" {
		t.Fatalf("结果不对：%+v", items[0])
	}
	if items[0].Source != filePythonVersion {
		t.Fatalf("来源必须能回显：%q", items[0].Source)
	}
}

func TestDetectPythonFromPyProject(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, filePyProject, `[project]
name = "demo"
requires-python = ">=3.11,<4"
`)
	items := DetectRequirements(root)
	if len(items) != 1 || items[0].Constraint != ">=3.11" {
		t.Fatalf("应当取第一个条件：%+v", items)
	}
	if items[0].Source != filePyProject+"#requires-python" {
		t.Fatalf("来源不对：%q", items[0].Source)
	}
}

func TestDetectNodeFromNvmrcAndEngines(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, fileNodeVersion, "v22.11.0\n")
	writeProjectFile(t, root, filePackageJSON, `{"engines":{"node":">=20 <22"}}`)

	items := DetectRequirements(root)
	// .nvmrc 优先级高于 package.json#engines
	if len(items) != 1 || items[0].Constraint != "22.11.0" {
		t.Fatalf("应当取 .nvmrc 并去掉 v 前缀：%+v", items)
	}

	// 只有 package.json 时取第一个条件
	root2 := t.TempDir()
	writeProjectFile(t, root2, filePackageJSON, `{"engines":{"node":">=20 <22"}}`)
	items2 := DetectRequirements(root2)
	if len(items2) != 1 || items2[0].Constraint != ">=20" {
		t.Fatalf("应当取第一个条件：%+v", items2)
	}
}

func TestDetectNodeLTS(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, fileNodeVersion, "lts/*\n")
	items := DetectRequirements(root)
	if len(items) != 1 || items[0].Constraint != "lts" {
		t.Fatalf("lts/* 应当归一化成 lts：%+v", items)
	}
}

func TestDetectJDKFromFiles(t *testing.T) {
	// .java-version 优先
	root := t.TempDir()
	writeProjectFile(t, root, fileJavaVersion, "21.0.5\n")
	items := DetectRequirements(root)
	if len(items) != 1 || items[0].Kind != KindJDK || items[0].Constraint != "21.0.5" {
		t.Fatalf("结果不对：%+v", items)
	}

	// pom.xml 的 <release>
	root2 := t.TempDir()
	writeProjectFile(t, root2, filePomXML, `<project><properties><maven.compiler.release>17</maven.compiler.release></properties></project>`)
	items2 := DetectRequirements(root2)
	if len(items2) != 1 || items2[0].Constraint != "17" {
		t.Fatalf("pom 解析不对：%+v", items2)
	}

	// gradle 的 JavaLanguageVersion
	root3 := t.TempDir()
	writeProjectFile(t, root3, fileGradleKTS, `java { toolchain { languageVersion = JavaLanguageVersion.of(21) } }`)
	items3 := DetectRequirements(root3)
	if len(items3) != 1 || items3[0].Constraint != "21" {
		t.Fatalf("gradle 解析不对：%+v", items3)
	}

	// gradle 的旧写法 sourceCompatibility = 1.8 → 8
	root4 := t.TempDir()
	writeProjectFile(t, root4, fileGradle, `sourceCompatibility = 1.8`)
	items4 := DetectRequirements(root4)
	if len(items4) != 1 || items4[0].Constraint != "8" {
		t.Fatalf("1.8 应当归一化成 8：%+v", items4)
	}
}

func TestDetectExplicitConfigWins(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, filePythonVersion, "3.10.0\n")
	writeProjectFile(t, root, filepath.Join(chironDirName, fileChironRuntimes),
		`{"runtimes":{"python":"3.12.9","node":"22.11.0"}}`)

	items := DetectRequirements(root)
	// 显式声明排在前面，且同一 kind 不重复
	if len(items) != 2 {
		t.Fatalf("应当是 python + node 两条：%+v", items)
	}
	if items[0].Kind != KindPython || items[0].Constraint != "3.12.9" || !items[0].Explicit {
		t.Fatalf("显式声明应当胜出：%+v", items[0])
	}
}

func TestDetectMixedLanguageProject(t *testing.T) {
	// 混合语言：Python + Node + JDK 同仓库（用户 E 的场景）
	root := t.TempDir()
	writeProjectFile(t, root, filePythonVersion, "3.12.9")
	writeProjectFile(t, root, fileNodeVersion, "22.11.0")
	writeProjectFile(t, root, fileJavaVersion, "21")

	items := DetectRequirements(root)
	if len(items) != 3 {
		t.Fatalf("应当探测到三种语言：%+v", items)
	}
	kinds := map[Kind]bool{}
	for _, item := range items {
		kinds[item.Kind] = true
	}
	for _, kind := range []Kind{KindPython, KindNode, KindJDK} {
		if !kinds[kind] {
			t.Fatalf("缺 %s：%+v", kind, items)
		}
	}
}

func TestDetectEmptyProjectReturnsNothing(t *testing.T) {
	if items := DetectRequirements(t.TempDir()); len(items) != 0 {
		t.Fatalf("空项目不该有需求：%+v", items)
	}
	// 空路径也不该 panic
	if items := DetectRequirements(""); len(items) != 0 {
		t.Fatalf("空路径应当返回空：%+v", items)
	}
}

func TestValidateExplicitConfigReportsBrokenFile(t *testing.T) {
	root := t.TempDir()
	if err := ValidateExplicitConfig(root); err != nil {
		t.Fatalf("没有配置文件时不该报错：%v", err)
	}
	writeProjectFile(t, root, filepath.Join(chironDirName, fileChironRuntimes), "{not json")
	if err := ValidateExplicitConfig(root); err == nil {
		t.Fatal("坏 JSON 必须报错（探测静默跳过，校验必须显式报告）")
	}
}

func TestNormalizeConstraintText(t *testing.T) {
	cases := map[string]string{
		"v22.11.0":   "22.11.0",
		"=3.12.9":    "3.12.9",
		"3.12.9b1":   "3.12.9",
		">=3.11,<4":  ">=3.11",
		">=20 <21":   ">=20",
		"  21.0.5  ": "21.0.5",
	}
	for input, want := range cases {
		if got := normalizeConstraintText(input); got != want {
			t.Fatalf("%q → %q，期望 %q", input, got, want)
		}
	}
}
