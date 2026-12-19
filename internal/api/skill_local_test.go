package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 技能页的端到端回归：**临时目录当技能根 → 安装 → 列表 → 停用 → 删除**。
//
// 这个用例钉住的是原始故障：装成功的技能写在一个目录里，而 `/v1/skills`
// 读的是另一处（桌面版根本没有引擎），于是页面上什么都不显示。测试把根
// 固定成临时目录，并只经由 HTTP 层操作，所以「装到哪」与「扫哪里」必须
// 是同一个地方，否则下面第一次列表断言就会失败。

func newSkillTestServer(t *testing.T) (*http.ServeMux, string) {
	t.Helper()
	root := t.TempDir()
	handler := NewSkillHandler(nil, root)
	passthrough := func(next http.Handler) http.Handler { return next }
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux, passthrough, passthrough, passthrough)
	return mux, root
}

func skillRequest(t *testing.T, mux *http.ServeMux, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	payload := map[string]any{}
	if recorder.Body.Len() > 0 {
		_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
	}
	return recorder, payload
}

func listedSkills(t *testing.T, payload map[string]any) []map[string]any {
	t.Helper()
	data, _ := payload["data"].(map[string]any)
	if data == nil {
		t.Fatalf("响应里没有 data：%v", payload)
	}
	raw, _ := data["skills"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if dict, ok := item.(map[string]any); ok {
			out = append(out, dict)
		}
	}
	return out
}

func findListed(t *testing.T, items []map[string]any, name string) map[string]any {
	t.Helper()
	for _, item := range items {
		if item["name"] == name {
			return item
		}
	}
	return nil
}

func TestLocalSkillsInstallListDisableDelete(t *testing.T) {
	mux, root := newSkillTestServer(t)

	skillMD := "---\nname: demo-skill\ndescription: 回归测试用的技能\nversion: 0.1.0\n---\n\n按步骤执行。\n"
	installBody, _ := json.Marshal(map[string]any{
		"inline": skillMD,
		"origin": "market:builtin/demo-skill",
	})

	// ---------- 1. 安装 ----------
	recorder, payload := skillRequest(t, mux, http.MethodPost, "/v1/skills/install", string(installBody))
	if recorder.Code != http.StatusOK {
		t.Fatalf("安装应当成功，得到 %d：%s", recorder.Code, recorder.Body.String())
	}
	data, _ := payload["data"].(map[string]any)
	if data == nil || data["name"] != "demo-skill" {
		t.Fatalf("安装返回不对：%v", payload)
	}
	// **落盘位置就是列表根**
	onDisk := filepath.Join(root, "demo-skill", "SKILL.md")
	if _, err := os.Stat(onDisk); err != nil {
		t.Fatalf("SKILL.md 未写到技能根 %s：%v", root, err)
	}
	if got, _ := data["root"].(string); got != root {
		t.Fatalf("安装根与列表根不一致：%q vs %q", got, root)
	}
	t.Logf("安装落盘：%s", onDisk)
	t.Logf("列表根：%s", data["root"])

	// ---------- 2. 列表立刻能看到 ----------
	recorder, payload = skillRequest(t, mux, http.MethodGet, "/v1/skills", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("列表应当成功，得到 %d：%s", recorder.Code, recorder.Body.String())
	}
	items := listedSkills(t, payload)
	if len(items) != 1 {
		t.Fatalf("列表应有 1 条，实际 %d：%v", len(items), items)
	}
	entry := findListed(t, items, "demo-skill")
	if entry == nil {
		t.Fatalf("列表里没有刚装的技能：%v", items)
	}
	t.Logf("列表返回：count=%v entry=%v", payload["data"].(map[string]any)["count"], entry)
	if entry["enabled"] != true {
		t.Fatalf("新装的技能应当启用：%v", entry["enabled"])
	}
	if entry["source"] != "user" {
		t.Fatalf("source 应当是 user：%v", entry["source"])
	}
	if entry["origin"] != "market:builtin/demo-skill" {
		t.Fatalf("origin 没写进 sidecar：%v", entry["origin"])
	}

	// ---------- 3. 重启后仍在（新 handler 读同一个根） ----------
	restarted := NewSkillHandler(nil, root)
	restartMux := http.NewServeMux()
	passthrough := func(next http.Handler) http.Handler { return next }
	restarted.RegisterRoutes(restartMux, passthrough, passthrough, passthrough)
	recorder, payload = skillRequest(t, restartMux, http.MethodGet, "/v1/skills", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("重启后列表应当成功：%d", recorder.Code)
	}
	if findListed(t, listedSkills(t, payload), "demo-skill") == nil {
		t.Fatalf("重启后技能消失了：%v", payload)
	}

	// ---------- 4. 停用：仍然在列表里，只是 enabled=false ----------
	recorder, _ = skillRequest(t, restartMux, http.MethodPut, "/v1/skills/demo-skill", `{"enabled":false}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("停用应当成功，得到 %d：%s", recorder.Code, recorder.Body.String())
	}
	recorder, payload = skillRequest(t, restartMux, http.MethodGet, "/v1/skills", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("停用后列表应当成功：%d", recorder.Code)
	}
	items = listedSkills(t, payload)
	if len(items) != 1 {
		t.Fatalf("停用不该让技能消失，实际 %d 条：%v", len(items), items)
	}
	entry = findListed(t, items, "demo-skill")
	if entry == nil {
		t.Fatal("停用后列表里没有这个技能")
	}
	if entry["enabled"] != false {
		t.Fatalf("enabled 应当是 false：%v", entry["enabled"])
	}
	t.Logf("停用后仍在列表：count=%d enabled=%v", len(items), entry["enabled"])
	if _, err := os.Stat(filepath.Join(root, "demo-skill", "SKILL.md")); err != nil {
		t.Fatalf("停用不该删文件：%v", err)
	}

	// ---------- 5. meta：auto_inject 独立于 enabled ----------
	recorder, _ = skillRequest(t, restartMux, http.MethodPatch, "/v1/skills/demo-skill/meta", `{"auto_inject":false}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("改 auto_inject 应当成功，得到 %d：%s", recorder.Code, recorder.Body.String())
	}
	_, payload = skillRequest(t, restartMux, http.MethodGet, "/v1/skills", "")
	entry = findListed(t, listedSkills(t, payload), "demo-skill")
	if entry == nil {
		t.Fatal("改 auto_inject 之后技能消失了")
	}
	if entry["auto_inject"] != false {
		t.Fatalf("auto_inject 应当是 false：%v", entry["auto_inject"])
	}
	if entry["enabled"] != false {
		t.Fatalf("改 auto_inject 不该把 enabled 冲掉：%v", entry["enabled"])
	}

	// ---------- 6. 重新启用 ----------
	recorder, _ = skillRequest(t, restartMux, http.MethodPut, "/v1/skills/demo-skill", `{"enabled":true}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("重新启用应当成功：%d", recorder.Code)
	}
	_, payload = skillRequest(t, restartMux, http.MethodGet, "/v1/skills", "")
	if entry = findListed(t, listedSkills(t, payload), "demo-skill"); entry == nil || entry["enabled"] != true {
		t.Fatalf("重新启用没生效：%v", entry)
	}

	// ---------- 7. 删除 ----------
	recorder, _ = skillRequest(t, restartMux, http.MethodDelete, "/v1/skills/demo-skill", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("删除应当成功，得到 %d：%s", recorder.Code, recorder.Body.String())
	}
	_, payload = skillRequest(t, restartMux, http.MethodGet, "/v1/skills", "")
	if items = listedSkills(t, payload); len(items) != 0 {
		t.Fatalf("删除后列表应当为空：%v", items)
	}
	if _, err := os.Stat(filepath.Join(root, "demo-skill")); !os.IsNotExist(err) {
		t.Fatalf("删除后目录应当不存在：%v", err)
	}

	// ---------- 8. 再删一次 → 404 ----------
	recorder, _ = skillRequest(t, restartMux, http.MethodDelete, "/v1/skills/demo-skill", "")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("删除不存在的技能应当 404，得到 %d：%s", recorder.Code, recorder.Body.String())
	}
}

// **直接放置一个技能包**（不走安装接口）也必须出现在列表里：这证明列表
// 扫的就是那个根，而不是安装接口自己维护的一份索引。
func TestLocalSkillsListReadsPloppedDirectory(t *testing.T) {
	mux, root := newSkillTestServer(t)

	dir := filepath.Join(root, "plopped")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: plopped\ndescription: 直接放进根里的技能\n---\n\n正文\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	// 一份「已安装但停用」的 sidecar
	if err := os.WriteFile(filepath.Join(dir, ".skill.json"), []byte(`{"enabled":false}`), 0o644); err != nil {
		t.Fatal(err)
	}

	recorder, payload := skillRequest(t, mux, http.MethodGet, "/v1/skills", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("列表应当成功：%d %s", recorder.Code, recorder.Body.String())
	}
	entry := findListed(t, listedSkills(t, payload), "plopped")
	if entry == nil {
		t.Fatalf("直接放进去的技能没被列出：%v", payload)
	}
	if entry["enabled"] != false {
		t.Fatalf("sidecar 里的 enabled=false 应当生效：%v", entry["enabled"])
	}
}

// **安装失败不是成功**：内容坏掉时要 400，且不留下半个技能。
func TestLocalSkillsInstallRejectsBadPayload(t *testing.T) {
	mux, root := newSkillTestServer(t)

	recorder, _ := skillRequest(t, mux, http.MethodPost, "/v1/skills/install", `{}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("空请求应当 400，得到 %d：%s", recorder.Code, recorder.Body.String())
	}

	recorder, _ = skillRequest(t, mux, http.MethodPost, "/v1/skills/install",
		`{"inline":"---\nname: ../escape\ndescription: 越界\n---\n\n正文\n"}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("非法技能名应当 400，得到 %d：%s", recorder.Code, recorder.Body.String())
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("失败的安装不该留文件：%v", entries)
	}
}

// **技能根的取值顺序**：显式环境变量 → 数据目录 → 兜底。
//
// 这条路径是「装到哪、扫哪里」的唯一答案，所以钉住它：桌面版数据目录
// 由启动器注入 `CHIRON_DATA_DIR`（与 plugins/media 同级），技能页与
// 安装动作都从这里取根，两边不可能再各写一处。
func TestSkillDataRootResolution(t *testing.T) {
	override := t.TempDir()
	t.Setenv("CHIRON_SKILLS_DIR", override)
	if got := skillDataRoot(); got != override {
		t.Fatalf("显式覆盖没生效：%q vs %q", got, override)
	}

	dataDir := t.TempDir()
	t.Setenv("CHIRON_SKILLS_DIR", "")
	t.Setenv("CHIRON_DATA_DIR", dataDir)
	want := filepath.Join(dataDir, "skills")
	if got := skillDataRoot(); got != want {
		t.Fatalf("应当落在数据目录下的 skills：%q vs %q", got, want)
	}
}

// **同一份内容重复安装是幂等的**，不同内容才是 409。
func TestLocalSkillsInstallIdempotent(t *testing.T) {
	mux, _ := newSkillTestServer(t)
	body, _ := json.Marshal(map[string]any{
		"inline": "---\nname: idem\ndescription: 幂等测试\n---\n\n正文\n",
	})

	recorder, payload := skillRequest(t, mux, http.MethodPost, "/v1/skills/install", string(body))
	if recorder.Code != http.StatusOK {
		t.Fatalf("首次安装应当成功：%d %s", recorder.Code, recorder.Body.String())
	}
	_ = payload

	recorder, payload = skillRequest(t, mux, http.MethodPost, "/v1/skills/install", string(body))
	if recorder.Code != http.StatusOK {
		t.Fatalf("重复安装同一份内容应当成功：%d %s", recorder.Code, recorder.Body.String())
	}
	data, _ := payload["data"].(map[string]any)
	if data == nil || data["already_installed"] != true {
		t.Fatalf("应当标记 already_installed：%v", payload)
	}
}
