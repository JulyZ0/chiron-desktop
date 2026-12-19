package skill

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// UpdateSkillSidecar 读-改-写一个技能目录的 sidecar（`.skill.json`）。
//
// 为什么不是「直接写一份新文件」：sidecar 里还有 `origin` / `version` /
// `auto_inject` 等由安装动作写下的字段。切换一次 `enabled` 就把
// `origin=market:...` 冲掉，会让这个技能在页面上从「市场」变成「本地」，
// 也让升级失去来源。所以这里必须合并而不是覆盖。
//
// 已存在但**不是合法 JSON** 时返回错误而不是覆盖：那是一份用户/其它
// 环节写坏的数据，静默丢弃等于把它彻底毁掉。
//
// 写入走「同目录临时文件 + rename」：半截文件会让下一次列表出现
// 「技能加载失败」的告警，而 rename 在同一分区上是原子的。
func UpdateSkillSidecar(skillDir string, updates map[string]any) (string, error) {
	if len(updates) == 0 {
		return "", fmt.Errorf("skill sidecar update is empty")
	}
	sidecar := filepath.Join(skillDir, SkillMetaFileName)

	meta := map[string]any{}
	if raw, err := os.ReadFile(sidecar); err == nil {
		if err := json.Unmarshal(raw, &meta); err != nil {
			return "", fmt.Errorf("skill sidecar is not valid JSON: %v", err)
		}
		if meta == nil {
			meta = map[string]any{}
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("skill sidecar unreadable: %v", err)
	}

	for key, value := range updates {
		meta[key] = value
	}

	encoded, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", fmt.Errorf("skill sidecar encode failed: %v", err)
	}
	encoded = append(encoded, '\n')

	temp, err := os.CreateTemp(skillDir, ".skill-json-*")
	if err != nil {
		return "", fmt.Errorf("skill sidecar write failed: %v", err)
	}
	tempPath := temp.Name()
	if _, err := temp.Write(encoded); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("skill sidecar write failed: %v", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("skill sidecar write failed: %v", err)
	}
	if err := os.Rename(tempPath, sidecar); err != nil {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("skill sidecar write failed: %v", err)
	}
	return sidecar, nil
}
