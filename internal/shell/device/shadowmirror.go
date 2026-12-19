package device

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// shadowMetaRootKeys 是 meta.json 里可能记录「这个影子属于哪个真实项目」的键。
//
// 影子目录名是 SafeComponent(projectID)，而 projectID 不一定是路径（可能是库里的
// 项目 id），所以光靠目录名推不出映射，必须回读 meta 里的真实根。
var shadowMetaRootKeys = []string{"project_root", "projectRoot", "root", "project", "workspace_root"}

// shadowTarget 把「真实项目里的路径」映射到影子工作树里的对应路径。
//
// 为什么打开一律走影子：这一轮真正的内容在影子里。真实根里的同名文件可能还是
// 旧的，甚至因为占位脱敏而不可用。因此找不到影子时返回 ok=false，让调用方明确
// 回「暂不支持打开」，而不是退回去打开真实文件——那会让人以为看到的是影子内容。
func (s *Service) shadowTarget(req OpenPathRequest) (target, worktree string, ok bool) {
	raw := strings.TrimSpace(req.Target)
	if raw == "" || !filepath.IsAbs(raw) {
		return "", "", false
	}
	target = canonicalizeDir(raw)
	if target == "" {
		return "", "", false
	}

	// 没有声明的项目根就无法定位相对路径（影子是按项目建的）。
	screened := screenRootCandidate(strings.TrimSpace(req.Root))
	if !screened.OK {
		return "", "", false
	}
	rel, err := filepath.Rel(canonicalizeDir(screened.Root), target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", false
	}

	// 影子可能是用**另一种写法的项目根**建的。
	//
	// 实测：CI 上 t.TempDir() 返回 8.3 短名（C:\Users\RUNNER~1\...），而这里拿到的是
	// 展开后的长名；SafeComponent 之后影子目录名不同，于是"明明有影子却说没有"
	// （本地通过、CI 失败）。所以两种写法都试一遍。
	candidateRoots := shadowRootCandidates(screened.Root, strings.TrimSpace(req.Root))

	for _, shadowRoot := range s.shadowRoots() {
		for _, candidate := range candidateRoots {
			if wt := existingDir(isolation.ShadowWorktree(shadowRoot, candidate)); wt != "" {
				return filepath.Join(wt, rel), wt, true
			}
		}
		// 目录名对不上（projectID 是库里 id）时，回读每个影子的 meta.json。
		if wt, root := shadowWorktreeByMeta(shadowRoot); wt != "" && sameRoot(root, screened.Root) {
			return filepath.Join(wt, rel), wt, true
		}
	}
	return "", "", false
}

// shadowRootCandidates 给出用于定位影子目录的项目根写法。
//
// 第一个是规范化后的根；若调用方给的原样写法与它不同（8.3 短名、符号链接、
// 尾部分隔符等），也一并作为候选——影子是按"当时那个字符串"算目录名的。
func shadowRootCandidates(canonical, raw string) []string {
	candidates := []string{canonical}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return candidates
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned != canonical {
		candidates = append(candidates, cleaned)
	}
	return candidates
}

func (s *Service) shadowRoots() []string {
	if s.opts.ShadowRoots == nil {
		return nil
	}
	out := make([]string, 0, 2)
	for _, root := range s.opts.ShadowRoots() {
		if trimmed := strings.TrimSpace(root); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// defaultShadowRoots 给出影子根候选：显式环境变量优先，其次是数据目录下的 shadows。
func (s *Service) defaultShadowRoots() []string {
	if env := strings.TrimSpace(os.Getenv(isolation.ShadowRootEnv)); env != "" {
		return []string{env}
	}
	dir, err := s.userDataDir()
	if err != nil {
		return nil
	}
	return []string{filepath.Join(dir, "shadows")}
}

// existingDir 返回目录的真实路径；不存在或不是目录时返回空串。
func existingDir(path string) string {
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return ""
	}
	return path
}

// shadowWorktreeByMeta 扫一遍影子根，找出第一个记录了项目真实根的影子。
func shadowWorktreeByMeta(shadowRoot string) (worktree, root string) {
	entries, err := os.ReadDir(shadowRoot)
	if err != nil {
		return "", ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(shadowRoot, entry.Name())
		raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			continue
		}
		var meta map[string]any
		if err := json.Unmarshal(raw, &meta); err != nil {
			continue
		}
		candidate := metaString(meta, "worktree")
		if candidate == "" {
			candidate = filepath.Join(dir, "worktree")
		}
		candidate = existingDir(candidate)
		if candidate == "" {
			continue
		}
		for _, key := range shadowMetaRootKeys {
			if value := metaString(meta, key); value != "" {
				return candidate, value
			}
		}
	}
	return "", ""
}

func metaString(meta map[string]any, key string) string {
	value, ok := meta[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

// sameRoot 比较两个项目根是否指向同一处（大小写与分隔符容错）。
func sameRoot(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(canonicalizeDir(a), canonicalizeDir(b))
}
