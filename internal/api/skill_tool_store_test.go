package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillToolStoreInstallListAndRun(t *testing.T) {
	root := t.TempDir()
	store := &skillToolStore{root: root}

	installed, err := store.Install(context.Background(), "", `{"name":"demo","description":"演示技能","prompt":"请处理 $topic"}`, "")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if installed["ok"] != true || installed["name"] != "demo" {
		t.Fatalf("Install: %+v", installed)
	}
	target := filepath.Join(root, ".chiron", "skills", "demo", "SKILL.md")
	if _, statErr := os.Stat(target); statErr != nil {
		t.Fatalf("SKILL.md 未写入：%v", statErr)
	}

	listed, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if listed["count"] != 1 {
		t.Fatalf("List: %+v", listed)
	}

	run, err := store.Run(context.Background(), "demo", map[string]any{"topic": "登录链路"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if run["mode"] != "prompt" {
		t.Fatalf("Run: %+v", run)
	}
	if !strings.Contains(run["prompt"].(string), "登录链路") {
		t.Fatalf("参数未渲染：%+v", run)
	}
}

func TestSkillToolStoreGenerate(t *testing.T) {
	root := t.TempDir()
	store := &skillToolStore{
		root: root,
		chat: func(ctx context.Context, system, user string) (string, error) {
			return "```markdown\n---\nname: gen-demo\ndescription: 生成出来的技能\nversion: 0.1.0\n---\n\n按步骤执行。\n```", nil
		},
	}
	result, err := store.Generate(context.Background(), "生成一个演示技能", "", true)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if result["ok"] != true || result["name"] != "gen-demo" {
		t.Fatalf("Generate: %+v", result)
	}
	target := filepath.Join(root, ".chiron", "skills", "gen-demo", "SKILL.md")
	if _, statErr := os.Stat(target); statErr != nil {
		t.Fatalf("生成的技能未写入：%v", statErr)
	}
}

func TestSkillToolStoreDiscoverRemote(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("---\nname: remote-demo\ndescription: 远程技能\nversion: 1.2.0\n---\n\n远程正文\n"))
	}))
	defer server.Close()

	store := &skillToolStore{root: t.TempDir()}
	result, err := store.Discover(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if result["ok"] != true || result["name"] != "remote-demo" || result["version"] != "1.2.0" {
		t.Fatalf("Discover: %+v", result)
	}
}

func TestSkillToolStoreRejectsTraversal(t *testing.T) {
	store := &skillToolStore{root: t.TempDir()}
	result, err := store.Install(context.Background(), "", `{"name":"../evil","description":"bad"}`, "")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if result["ok"] != false {
		t.Fatalf("路径穿越应当被拒绝：%+v", result)
	}
}
