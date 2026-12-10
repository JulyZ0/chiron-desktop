package runtime

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 跨语言契约测试：`scripts/build_runtime_index.py` 产出的 index.json
// 必须能被 Go 侧 `ParseManifest` 完整读进来。
//
// 这条测试存在的理由：两边的字段名靠约定对齐（snake_case），
// 而 Go 的 JSON 解码在没有 tag 时只做大小写不敏感匹配——
// `path_dirs` / `size_bytes` 会被**静默丢弃**，导致"清单写了却不生效"。

// pythonIndexJSON 是 build_runtime_index.py 的输出形状（与真实生成物一致）。
const pythonIndexJSON = `{
  "schema": 1,
  "base_url": "https://github.com/JulyZ0/chiron-desktop/releases/download/V0.261211.01",
  "runtimes": [
    {
      "kind": "jdk",
      "version": "21.0.5+11",
      "platform": "windows-x86_64",
      "file": "runtimes/jdk/OpenJDK21U-jdk_x64_windows_hotspot_21.0.5_11.zip",
      "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "size_bytes": 190000000,
      "root": "jdk-21.0.5+11",
      "entry": "bin/java.exe",
      "path_dirs": ["bin"],
      "source": "https://github.com/adoptium/...",
      "env": {"JAVA_HOME": "{root}"}
    },
    {
      "kind": "node",
      "version": "22.11.0",
      "platform": "windows-x86_64",
      "file": "runtimes/node/node-v22.11.0-win-x64.zip",
      "sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      "size_bytes": 30000000,
      "root": "node-v22.11.0-win-x64",
      "entry": "node.exe",
      "path_dirs": ["."],
      "lts": true
    },
    {
      "name": "pnpm",
      "kind": "node",
      "version": "9.12.3",
      "platform": "windows-x86_64",
      "file": "runtimes/components/pnpm/pnpm-9.12.3-win-x64.zip",
      "sha256": "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
      "size_bytes": 8000000,
      "entry": "pnpm.exe",
      "path_dirs": ["."]
    }
  ]
}`

func TestIndexJSONContractWithGoParser(t *testing.T) {
	manifest, err := ParseManifest([]byte(pythonIndexJSON))
	if err != nil {
		t.Fatalf("解析 Python 生成的 index 失败：%v", err)
	}
	if len(manifest.Runtimes) != 3 {
		t.Fatalf("应当有 3 条：%d", len(manifest.Runtimes))
	}

	jdk, ok := manifest.Lookup(KindJDK, "21.0.5+11", "windows-x86_64")
	if !ok {
		t.Fatal("应当查到 jdk")
	}
	// 这三个字段最容易因缺少 json tag 而静默丢失
	if len(jdk.PathDirs) != 1 || jdk.PathDirs[0] != "bin" {
		t.Fatalf("path_dirs 丢了：%+v", jdk.PathDirs)
	}
	if jdk.SizeBytes != 190000000 {
		t.Fatalf("size_bytes 丢了：%d", jdk.SizeBytes)
	}
	if jdk.Env["JAVA_HOME"] != "{root}" {
		t.Fatalf("env 丢了：%+v", jdk.Env)
	}
	// url 应当由 base_url + file 拼出
	want := "https://github.com/JulyZ0/chiron-desktop/releases/download/V0.261211.01/" +
		"runtimes/jdk/OpenJDK21U-jdk_x64_windows_hotspot_21.0.5_11.zip"
	if jdk.URL != want {
		t.Fatalf("base_url + file 没拼对：\n%q\n%q", jdk.URL, want)
	}
	// root 保留
	if jdk.Root != "jdk-21.0.5+11" {
		t.Fatalf("root 丢了：%q", jdk.Root)
	}

	// 组件必须能被单独查到，且不能污染运行时版本列表
	if _, ok := manifest.LookupComponent("pnpm", "9.12.3", "windows-x86_64"); !ok {
		t.Fatal("应当查到 pnpm 组件")
	}
	for _, version := range manifest.Versions(KindNode) {
		if version == "9.12.3" {
			t.Fatalf("组件版本混进了 node 运行时列表：%v", manifest.Versions(KindNode))
		}
	}
}

func TestIndexJSONRoundTripThroughGo(t *testing.T) {
	// Go 侧再序列化 → 再解析，字段不能丢（否则前端/缓存会看到残缺清单）
	first, err := ParseManifest([]byte(pythonIndexJSON))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := marshalJSON(first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("二次解析失败：%v", err)
	}
	jdk1, _ := first.Lookup(KindJDK, "21.0.5+11", "")
	jdk2, _ := second.Lookup(KindJDK, "21.0.5+11", "")
	if jdk1.Entry != jdk2.Entry || len(jdk2.PathDirs) != 1 || jdk2.SizeBytes != jdk1.SizeBytes {
		t.Fatalf("round-trip 丢字段：\n%+v\n%+v", jdk1, jdk2)
	}
}

// TestPythonIndexBuilderMatchesGoParser 直接调用 Python 脚本，验证真实生成物。
//
// 跳过条件：没有 python 或没有清单文件。
func TestPythonIndexBuilderMatchesGoParser(t *testing.T) {
	pythonExe, err := exec.LookPath("python")
	if err != nil {
		t.Skip("没有 python，跳过跨语言契约测试")
	}
	manifestPath := filepath.Join("..", "..", "scripts", "runtimes", "manifest.yaml")
	if _, statErr := os.Stat(manifestPath); statErr != nil {
		t.Skipf("找不到清单：%v", statErr)
	}
	// 必须是绝对路径：下面会把 cwd 切到 repoRoot，再传给它自己时相对路径会二次解析
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	vendor := filepath.Join(t.TempDir(), "vendor")
	out := filepath.Join(t.TempDir(), "index.json")

	// 铺假文件（脚本默认不联网，缺文件会 fail-closed）
	script := `
import io, os, sys
sys.path.insert(0, os.path.join(sys.argv[1], "scripts"))
import build_runtime_index as b
m = b.parse_manifest(b.MANIFEST)
vendor = sys.argv[2]
for entry in (m.get("runtimes") or []) + (m.get("components") or []):
    target = os.path.join(vendor, entry["file"].replace("/", os.sep))
    os.makedirs(os.path.dirname(target), exist_ok=True)
    io.open(target, "wb").write(b"fake-" + entry.get("version", "x").encode())
`
	prepare := exec.Command(pythonExe, "-c", script, repoRoot, vendor)
	prepare.Dir = repoRoot
	if output, runErr := prepare.CombinedOutput(); runErr != nil {
		t.Fatalf("铺假文件失败：%v（%s）", runErr, string(output))
	}

	build := exec.Command(pythonExe,
		filepath.Join("scripts", "build_runtime_index.py"),
		"--vendor-dir", vendor,
		"--out", out,
		"--base-url", "https://example.test/releases/download/v1",
	)
	build.Dir = repoRoot
	if output, runErr := build.CombinedOutput(); runErr != nil {
		t.Fatalf("生成 index 失败：%v（%s）", runErr, output)
	}

	raw, readErr := os.ReadFile(out)
	if readErr != nil {
		t.Fatal(readErr)
	}
	manifest, parseErr := ParseManifest(raw)
	if parseErr != nil {
		t.Fatalf("Go 侧解析真实生成物失败：%v", parseErr)
	}
	if len(manifest.Runtimes) < 4 {
		t.Fatalf("清单条目太少：%d", len(manifest.Runtimes))
	}
	// 每条都必须有可下载地址与校验
	for _, spec := range manifest.Runtimes {
		if !strings.HasPrefix(spec.URL, "https://example.test/") {
			t.Fatalf("%s %s 的 url 没拼出：%q", spec.Kind, spec.Version, spec.URL)
		}
		if len(spec.SHA256) != 64 {
			t.Fatalf("%s %s 的 sha256 不对：%q", spec.Kind, spec.Version, spec.SHA256)
		}
		if spec.SizeBytes <= 0 {
			t.Fatalf("%s %s 的 size 不对：%d", spec.Kind, spec.Version, spec.SizeBytes)
		}
	}
}

// marshalJSON 是 json.Marshal 的薄封装。
func marshalJSON(value any) ([]byte, error) {
	return json.Marshal(value)
}
