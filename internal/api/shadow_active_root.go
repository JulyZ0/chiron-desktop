package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Shadow 模式的「当前生效根目录」（`/v1/internal/shadow/active-root`）的 Go 实现。
//
// 对应 Python `app.shadow.manager.active_root`：
//
//	非 shadow 模式            → 真实根
//	shadow 模式 + meta 存在且 worktree 是目录 → worktree
//	否则                      → 真实根
//
// 也就是说这个接口**只做一件事**：告诉调用方"现在该在哪个目录里读写"。
// 它不该失败：读不到 meta 就当影子没准备好，回真实根（Python 同样如此），
// 让上层继续用真实根工作，而不是把整个会话卡住。
//
// 目录布局必须与 Python 一致，否则两边会指向不同的 worktree：
//
//	<shadow_root>/<safe_component(project_id)>/meta.json
//	<shadow_root>/<safe_component(project_id)>/worktree
const (
	// shadowMetaFileName 是影子元数据文件名。
	shadowMetaFileName = "meta.json"
	// shadowWorktreeDirName 是 worktree 目录名。
	shadowWorktreeDirName = "worktree"
	// shadowSafeComponentMax 是安全化后的最大长度（与 Python 的 [:80] 一致）。
	shadowSafeComponentMax = 80
	// shadowSafeDigestChars 是冲突时附加的摘要长度。
	shadowSafeDigestChars = 12
)

// shadowUnsafeChars 对应 Python 的 `_SAFE_COMPONENT`（`[^A-Za-z0-9_.-]+`）。
var shadowUnsafeChars = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// ShadowSafeComponent 把 project_id 变成目录名。
//
// 与 Python `safe_component` 完全一致：非法字符换成 `_`、截 80、
// 去掉首尾的 `._-`、清洗后与原值不同则追加 12 位 sha256 前缀。
// **最后那条最容易漏**：少了它，两个不同的 project_id 清洗后可能撞成同一个目录。
func ShadowSafeComponent(value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		raw = "default"
	}
	cleaned := shadowUnsafeChars.ReplaceAllString(raw, "_")
	if len(cleaned) > shadowSafeComponentMax {
		cleaned = cleaned[:shadowSafeComponentMax]
	}
	cleaned = strings.Trim(cleaned, "._-")
	if cleaned == "" {
		cleaned = "default"
	}
	if cleaned != raw {
		sum := sha256.Sum256([]byte(raw))
		cleaned = cleaned + "-" + hex.EncodeToString(sum[:])[:shadowSafeDigestChars]
	}
	return cleaned
}

// ShadowProjectDir 返回某个 project 的影子目录。
func ShadowProjectDir(shadowRoot, projectID string) string {
	return filepath.Join(shadowRoot, ShadowSafeComponent(projectID))
}

// ShadowMeta 是 meta.json 里用到的字段（只取需要的）。
type ShadowMeta struct {
	Worktree string `json:"worktree"`
}

// LoadShadowMeta 读 meta.json；读不到或不是对象都返回 nil。
func LoadShadowMeta(shadowRoot, projectID string) *ShadowMeta {
	path := filepath.Join(ShadowProjectDir(shadowRoot, projectID), shadowMetaFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var probed map[string]any
	if err := json.Unmarshal(raw, &probed); err != nil {
		return nil
	}
	if probed == nil {
		return nil
	}
	meta := &ShadowMeta{}
	if worktree, ok := probed["worktree"].(string); ok {
		meta.Worktree = strings.TrimSpace(worktree)
	}
	return meta
}

// ShadowWorktree 返回 worktree 路径（meta 指定优先，否则按约定推）。
func ShadowWorktree(shadowRoot, projectID string, meta *ShadowMeta) string {
	if meta != nil && meta.Worktree != "" {
		return meta.Worktree
	}
	return filepath.Join(ShadowProjectDir(shadowRoot, projectID), shadowWorktreeDirName)
}

// ActiveShadowRootLocal 计算当前生效根。
//
// mode 为空或非 `shadow` 时**直接返回真实根**（不读盘）：这是最常见的路径，
// 不该为了"可能不是 shadow"付出一次文件读取。
func ActiveShadowRootLocal(ctx context.Context, projectID, realRoot string) string {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(realRoot) == "" {
		return realRoot
	}
	cfg := loadGlobalIsolation(ctx)
	if strings.ToLower(strings.TrimSpace(cfg.WorkspaceMode)) != WorkspaceModeShadow {
		return realRoot
	}
	shadowRoot := strings.TrimSpace(cfg.ShadowRoot)
	if shadowRoot == "" {
		return realRoot
	}
	meta := LoadShadowMeta(shadowRoot, projectID)
	worktree := ShadowWorktree(shadowRoot, projectID, meta)
	if meta != nil {
		if info, err := os.Stat(worktree); err == nil && info.IsDir() {
			return worktree
		}
	}
	return realRoot
}
