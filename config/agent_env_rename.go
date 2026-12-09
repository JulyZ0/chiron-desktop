package config

import (
	"fmt"
	"os"
	"sort"
	"strings"
)


var renamedAgentEnv = map[string]string{
	"AGENT_MAX_TOKENS": "AGENT_MAX_OUTPUT_TOKENS（网关：**单次调用**的 max output tokens）" +
		" 或 AGENT_RUN_MAX_TOKENS（引擎：一个 run **全程**的 token 预算）",
	"AGENT_MAX_TURNS": "AGENT_DEFAULT_MAX_TURNS（网关：每次提交的默认回合数）" +
		" 或 AGENT_RUN_MAX_TURNS（引擎：一个 run 的回合上限）",
	"AGENT_CONTEXT_LIMIT": "（该开关已删除：引擎按模型窗口的 **token** 预算压缩，没有" +
		"『消息条数上限』这个量；后台设置页的对应输入框也已摘掉）",
}

func ValidateRenamedAgentEnv() error {
	var stale []string
	for old, hint := range renamedAgentEnv {
		value, ok := os.LookupEnv(old)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		stale = append(stale, fmt.Sprintf("%s=%s ⇒ 请改用 %s", old, strings.TrimSpace(value), hint))
	}
	if len(stale) == 0 {
		return nil
	}
	sort.Strings(stale)
	return fmt.Errorf(
		"检测到已废弃的环境变量（M20 破坏性改名，旧名不再被任何一侧读取）：\n  - %s\n"+
			"改名原因：AGENT_MAX_TOKENS / AGENT_MAX_TURNS 在网关与引擎里**含义不同**，"+
			"同名会让一侧的配置静默顶掉另一侧；现在单次/默认一类的名字归网关，run 级的名字带 RUN_ 归引擎",
		strings.Join(stale, "\n  - "))
}
