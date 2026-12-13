package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/skill"
)

// 技能 REST 的**本地数据面**。
//
// 背景：`/v1/skills*` 原本整段转发给 Python 引擎，而桌面版已经把引擎删掉
// （gatewayboot 里 `upstreamClient` 恒为 nil），于是技能的「列表 / 安装 /
// 启停 / 删除」全部返回 `python engine not available`——页面永远空白，
// 而装到磁盘上的技能又被写到另一个根（工作区 `.chiron/skills`），
// 两边对不上。这里用 internal/skill 把这一层实现在 Go 侧，并且
// **写入口只有一个**：`skillDataRoot()`。

// skillDataRoot 返回「用户安装技能」的根目录。
//
// 三级：
//
//	CHIRON_SKILLS_DIR               → 显式指定（运维/测试）
//	<数据目录>/skills               → 桌面版默认（数据目录由启动器注入
//	                                  CHIRON_DATA_DIR，与 plugins/media 同级）
//	<进程 cwd>/data/skills          → 兜底（无 HOME 的极端环境）
//
// 与 `skill.SkillDefaultRoot`（`./data/skills`，相对 cwd）的区别：
// 桌面版的工作目录随安装方式变化，用相对路径会让「装完重启就找不到」。
func skillDataRoot() string {
	if override := strings.TrimSpace(os.Getenv(skill.SkillDataDirEnv)); override != "" {
		if absolute, err := filepath.Abs(override); err == nil {
			return absolute
		}
		return override
	}
	if dataDir := strings.TrimSpace(config.GetDefaultDataDir()); dataDir != "" {
		if absolute, err := filepath.Abs(filepath.Join(dataDir, skill.SkillDataDirName)); err == nil {
			return absolute
		}
		return filepath.Join(dataDir, skill.SkillDataDirName)
	}
	return filepath.Join("data", skill.SkillDataDirName)
}

// localSkillStore 返回技能页使用的数据面。
//
// 不注入工作区根：技能页是机器级的列表，安装写到共享根；工作区里的
// `<workspace>/.chiron/skills` 仍作为只读层被扫到（见 searchRoots）。
func localSkillStore() *skillToolStore {
	return &skillToolStore{shared: skillDataRoot()}
}

// ---------- 状态变更 ----------

// skillLocation 描述一个技能落在哪一层。
type skillLocation struct {
	// Name 是技能名。
	Name string
	// Dir 是技能目录。
	Dir string
	// Root 是它所在的扫描根。
	Root string
	// Scope 是该根对应的作用域。
	Scope string
}

// locate 找出一个技能落在哪个扫描层里（先命中先赢，与列表一致）。
func (s *skillToolStore) locate(name string) (skillLocation, error) {
	validName, err := skill.ValidateSkillName(name)
	if err != nil {
		return skillLocation{}, err
	}
	for _, entry := range s.searchRoots() {
		dir := filepath.Join(entry[0], validName)
		if _, statErr := os.Stat(filepath.Join(dir, skill.SkillMdFileName)); statErr == nil {
			return skillLocation{Name: validName, Dir: dir, Root: entry[0], Scope: entry[1]}, nil
		}
	}
	return skillLocation{}, fmt.Errorf("skill %q is not installed", validName)
}

// writable 判断一个技能是否可以在这个层里改（停用/删除只对可写层开放）。
func (s *skillToolStore) writable(location skillLocation) bool {
	return filepath.Clean(location.Root) == filepath.Clean(s.installRoot())
}

// SetSkillEnabled 启停一个技能。
//
// **不删目录、也不移出列表**：状态写在技能的 `.skill.json` 里，
// 页面据此显示「已安装未启用」，重启后仍然是这个状态。
func (s *skillToolStore) SetSkillEnabled(name string, enabled bool) (map[string]any, error) {
	location, err := s.locate(name)
	if err != nil {
		return nil, err
	}
	if !s.writable(location) {
		return nil, fmt.Errorf("skill %q belongs to the %s layer and cannot be toggled here",
			location.Name, location.Scope)
	}
	path, err := skill.UpdateSkillSidecar(location.Dir, map[string]any{"enabled": enabled})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"name":    location.Name,
		"enabled": enabled,
		"scope":   location.Scope,
		"sidecar": path,
	}, nil
}

// SetSkillAutoInject 设置「每轮自动注入」开关。
func (s *skillToolStore) SetSkillAutoInject(name string, autoInject bool) (map[string]any, error) {
	location, err := s.locate(name)
	if err != nil {
		return nil, err
	}
	if !s.writable(location) {
		return nil, fmt.Errorf("skill %q belongs to the %s layer and cannot be modified here",
			location.Name, location.Scope)
	}
	path, err := skill.UpdateSkillSidecar(location.Dir, map[string]any{"auto_inject": autoInject})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"name":        location.Name,
		"auto_inject": autoInject,
		"scope":       location.Scope,
		"sidecar":     path,
	}, nil
}

// DeleteSkill 删除一个用户安装的技能（内置/项目层拒绝）。
func (s *skillToolStore) DeleteSkill(name string) (map[string]any, error) {
	location, err := s.locate(name)
	if err != nil {
		return nil, err
	}
	if !s.writable(location) {
		return nil, fmt.Errorf("skill %q belongs to the %s layer and cannot be deleted here",
			location.Name, location.Scope)
	}
	if err := os.RemoveAll(location.Dir); err != nil {
		return nil, fmt.Errorf("skill %q could not be removed: %v", location.Name, err)
	}
	return map[string]any{"name": location.Name, "removed": true, "scope": location.Scope}, nil
}

// ---------- HTTP：本地分支 ----------

// skillInstallBody 是 `POST /v1/skills/install` 的请求体。
type skillInstallBody struct {
	URL     string `json:"url"`
	Inline  string `json:"inline"`
	File    string `json:"file"`
	Origin  string `json:"origin"`
	Enabled *bool  `json:"enabled"`
}

// localList 处理 `GET /v1/skills`。
func (h *SkillHandler) localList(w http.ResponseWriter, r *http.Request) {
	payload, err := h.local.List(r.Context())
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "skill list failed")
		return
	}
	OK(w, payload)
}

// localGet 处理 `GET /v1/skills/{name}`。
func (h *SkillHandler) localGet(w http.ResponseWriter, r *http.Request) {
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/skills/"), "/")
	if name == "" || name == "discover" {
		h.localDiscover(w, r)
		return
	}
	def, err := h.local.findSkill(name)
	if err != nil {
		NotFound(w, err.Error())
		return
	}
	item := skill.SkillDict(*def)
	item["scope"] = def.Scope
	item["source"] = def.Scope
	OK(w, item)
}

// localInstall 处理 `POST /v1/skills/install`。
func (h *SkillHandler) localInstall(w http.ResponseWriter, r *http.Request) {
	var body skillInstallBody
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	if h.local == nil {
		InternalError(w, "skill store unavailable")
		return
	}
	result, err := h.local.Install(r.Context(), body.URL, body.Inline, body.File)
	if err != nil {
		InternalError(w, "skill install failed")
		return
	}
	if result["ok"] != true {
		// **安装失败是 400 而不是 200**：前端按状态码决定要不要弹「安装成功」。
		detail, _ := result["error"].(string)
		if strings.Contains(detail, "already installed") {
			JSON(w, http.StatusConflict, APIResponse{Success: false, Error: detail})
			return
		}
		BadRequest(w, firstNonEmpty(detail, "skill install failed"))
		return
	}
	name, _ := result["name"].(string)
	// **安装后立刻把来源与启用状态写进 sidecar**：否则市场装的技能在页面
	// 里会显示成「本地」，而且没法在装完之后就被停用。
	if name != "" {
		updates := map[string]any{"enabled": true, "installed_at": float64(time.Now().Unix())}
		if origin := strings.TrimSpace(body.Origin); origin != "" {
			updates["origin"] = origin
		}
		if body.Enabled != nil {
			updates["enabled"] = *body.Enabled
		}
		dir := filepath.Join(h.local.installRoot(), name)
		if _, sidecarErr := skill.UpdateSkillSidecar(dir, updates); sidecarErr != nil {
			logAndRespond(w, sidecarErr, http.StatusInternalServerError, "skill sidecar write failed")
			return
		}
	}
	payload := map[string]any{
		"name":   name,
		"scope":  skill.SkillStoreScopeUser,
		"path":   result["path"],
		"root":   h.local.installRoot(),
		"source": result["source"],
	}
	if already, _ := result["already_installed"].(bool); already {
		payload["already_installed"] = true
	}
	if def, err := h.local.findSkill(name); err == nil {
		item := skill.SkillDict(*def)
		item["scope"] = def.Scope
		item["source"] = def.Scope
		payload["skill"] = item
	}
	OK(w, payload)
}

// localUpdate 处理 `PUT /v1/skills/{name}`（前端只发 `{enabled}`）。
func (h *SkillHandler) localUpdate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return
	}
	var body map[string]any
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	changed := map[string]any{"name": name}
	if raw, exists := body["enabled"]; exists {
		enabled, ok := raw.(bool)
		if !ok {
			BadRequest(w, "enabled must be a boolean")
			return
		}
		result, err := h.local.SetSkillEnabled(name, enabled)
		if err != nil {
			writeLocalSkillError(w, err)
			return
		}
		changed["enabled"] = enabled
		changed["sidecar"] = result["sidecar"]
	}
	if raw, exists := body["auto_inject"]; exists {
		autoInject, ok := raw.(bool)
		if !ok {
			BadRequest(w, "auto_inject must be a boolean")
			return
		}
		result, err := h.local.SetSkillAutoInject(name, autoInject)
		if err != nil {
			writeLocalSkillError(w, err)
			return
		}
		changed["auto_inject"] = autoInject
		changed["sidecar"] = result["sidecar"]
	}
	if len(changed) == 1 {
		BadRequest(w, "nothing to update: send enabled and/or auto_inject")
		return
	}
	OK(w, changed)
}

// localPatchMeta 处理 `PATCH /v1/skills/{name}/meta`（前端只发 `{auto_inject}`）。
func (h *SkillHandler) localPatchMeta(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return
	}
	var body map[string]any
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	raw, exists := body["auto_inject"]
	if !exists {
		BadRequest(w, "nothing to update: send auto_inject")
		return
	}
	autoInject, ok := raw.(bool)
	if !ok {
		BadRequest(w, "auto_inject must be a boolean")
		return
	}
	if _, err := h.local.SetSkillAutoInject(name, autoInject); err != nil {
		writeLocalSkillError(w, err)
		return
	}
	OK(w, map[string]any{
		"name":        name,
		"auto_inject": autoInject,
		"message":     BuildSkillUpdateMessage(name, autoInject),
	})
}

// localDelete 处理 `DELETE /v1/skills/{name}`。
func (h *SkillHandler) localDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return
	}
	if !validSkillName.MatchString(name) {
		BadRequest(w, "invalid skill name")
		return
	}
	result, err := h.local.DeleteSkill(name)
	if err != nil {
		writeLocalSkillError(w, err)
		return
	}
	OK(w, result)
}

// localRun 处理 `POST /v1/skills/{name}/run`。
func (h *SkillHandler) localRun(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return
	}
	var body struct {
		Params map[string]any `json:"params"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	result, err := h.local.Run(r.Context(), name, body.Params)
	if err != nil {
		InternalError(w, "skill run failed")
		return
	}
	if result["ok"] != true {
		detail, _ := result["error"].(string)
		BadRequest(w, firstNonEmpty(detail, "skill run failed"))
		return
	}
	OK(w, result)
}

// localGenerate 处理 `POST /v1/skills/generate`。
//
// 生成要一次模型调用，本地数据面拿不到编排器：明确回 503 + 原因，
// 而不是伪造一个空技能落盘。
func (h *SkillHandler) localGenerate(w http.ResponseWriter, r *http.Request) {
	ServiceUnavailable(w, "skill generation requires a model runtime, which is not attached in this mode")
}

// localDiscover 处理 `GET /v1/skills/discover`。
//
// 形状必须与前端 `discoverSkills()` 对齐：`{local: [...], remote: [...]}`。
// 本地面 = 已安装的技能（`installed: true`，且不给 install url——它们已经在
// 磁盘上），远端面 = 给定 URL 抓到的那一条（`installed: false`）。
func (h *SkillHandler) localDiscover(w http.ResponseWriter, r *http.Request) {
	url := strings.TrimSpace(r.URL.Query().Get("url"))

	local := make([]any, 0, 8)
	payload, err := h.local.List(r.Context())
	if err != nil {
		InternalError(w, "skill discover failed")
		return
	}
	if items, ok := payload["skills"].([]map[string]any); ok {
		for _, item := range items {
			local = append(local, map[string]any{
				"name":        item["name"],
				"description": item["description"],
				"version":     item["version"],
				"author":      item["author"],
				"source":      "",
				"installed":   true,
			})
		}
	}

	remote := make([]any, 0, 1)
	if url != "" {
		fetched, fetchErr := h.local.Discover(r.Context(), url)
		if fetchErr != nil {
			InternalError(w, "skill discover failed")
			return
		}
		if fetched["ok"] != true {
			detail, _ := fetched["error"].(string)
			BadRequest(w, firstNonEmpty(detail, "skill discover failed"))
			return
		}
		remote = append(remote, map[string]any{
			"name":        fetched["name"],
			"description": fetched["description"],
			"version":     fetched["version"],
			"author":      "",
			"source":      url,
			"catalog_url": url,
			"installed":   false,
		})
	}

	OK(w, map[string]any{"local": local, "remote": remote, "source": "local"})
}

// localUpgrade 处理 `POST /v1/skills/{name}/upgrade`。
//
// 本地不知道上游版本：内置技能随应用升级（前端有对应文案），
// 其它来源回 409，让前端显示「没有升级来源」，而不是假装已是最新。
func (h *SkillHandler) localUpgrade(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "name is required")
		return
	}
	location, err := h.local.locate(name)
	if err != nil {
		NotFound(w, err.Error())
		return
	}
	if location.Scope == skill.SkillStoreScopeBuiltin {
		OK(w, map[string]any{
			"name":     location.Name,
			"upgraded": false,
			"reason":   "bundled_with_app",
			"scope":    location.Scope,
		})
		return
	}
	JSON(w, http.StatusConflict, APIResponse{
		Success: false,
		Error:   "no upgrade source is configured for skill " + location.Name,
	})
}

// localRegister 处理 `POST /v1/skills/{name}/register`。
//
// 引擎版的 register 把技能登记进它自己的运行时；Go 侧没有那个运行时，
// 技能在磁盘上就是「已安装」。回 501 而不是假的 ok。
func (h *SkillHandler) localRegister(w http.ResponseWriter, r *http.Request) {
	NotImplemented(w, "skill register is not supported in local mode; installed skills are loaded from disk")
}

// writeLocalSkillError 把数据面的错误映射成合适的状态码。
func writeLocalSkillError(w http.ResponseWriter, err error) {
	message := err.Error()
	switch {
	case strings.Contains(message, "is not installed"):
		NotFound(w, message)
	case strings.Contains(message, "invalid skill name"):
		BadRequest(w, message)
	case strings.Contains(message, "cannot be"):
		Forbidden(w, message)
	default:
		InternalError(w, message)
	}
}

// skillDebugSnapshot 是 `GET /v1/skills` 的排障副产物（测试与诊断用）。
//
// 只有需要回答「装到哪、扫哪里」这两个问题时才需要它，所以不塞进列表
// 响应，避免把内部路径灌进页面。
func (s *skillToolStore) skillDebugSnapshot() map[string]any {
	roots := make([]string, 0, 4)
	for _, entry := range s.searchRoots() {
		roots = append(roots, entry[0])
	}
	return map[string]any{
		"install_root": s.installRoot(),
		"search_roots": roots,
	}
}
