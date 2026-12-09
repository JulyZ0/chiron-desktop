package mcp

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// 凭据投影的常量。对应 mcp/credential_projection.py:6-21。
//
// 这组常量的作用是**把秘密从可以进入模型上下文的文本里摘掉**。
// MCP 服务器的命令行参数、环境变量与 URL 里都可能带令牌，
// 而这些文本常常被原样写进错误消息或审计日志。
const (
	// MCPCredentialPlaceholder 是脱敏后的占位符。
	MCPCredentialPlaceholder = "[redacted]"
	// MCPMinSecretLen 是秘密的最短长度。
	//
	// **6**：太短的值（`1`、`on`、`key`）替换会把整段文本打碎，
	// 让错误消息变得不可读。6 是个下限，保证只替换看起来
	// 像真秘密的值。
	MCPMinSecretLen = 6
)

// MCPSensitiveEnvMarkers 是敏感环境变量的名标记。
//
// **用子串匹配而不是前缀**：`MY_API_KEY`、`GITHUB_TOKEN`、
// `AWS_SECRET_ACCESS_KEY` 都要命中。只匹配前缀的话 `MY_`
// 会漏掉，而真实配置里几乎没人把 `TOKEN` 写在开头。
var MCPSensitiveEnvMarkers = []string{
	"token", "secret", "password", "passwd", "api_key", "apikey", "access_key",
	"private_key", "credential", "auth",
}

// MCPSensitiveQueryKeys 是敏感的查询参数名。
var MCPSensitiveQueryKeys = map[string]struct{}{
	"token": {}, "access_token": {}, "api_key": {}, "apikey": {}, "key": {},
	"secret": {}, "password": {}, "sig": {}, "signature": {},
}

// MCPSensitiveFlags 是敏感的命令行开关。
var MCPSensitiveFlags = []string{
	"--token", "--api-key", "--apikey", "--key", "--secret", "--password", "--auth",
}

// IsSensitiveEnvName 判断一个环境变量名是否含敏感标记。
func IsSensitiveEnvName(name string) bool {
	lowered := strings.ToLower(name)
	for _, marker := range MCPSensitiveEnvMarkers {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

// CollectSecrets 从一个服务器定义里收集所有秘密值。
//
// 对应 `collect_secrets`。**四个来源**：
//
//	env      → 名命中的变量的值
//	URL      → 用户名、口令、查询串里的敏感键
//	args     → `--flag=value` 与 `--flag value` 两种形式
//	（去重、过滤短值、**按长度降序**）
//
// **按长度降序是关键**：`Redact` 是逐个字符串替换。如果先替换
// 短秘密（`abc123`），长秘密（`abc123xyz789`）里的那一段会被
// 先替换掉，于是长秘密永远匹配不上，**而它的剩余部分
// （`xyz789`）就留在了文本里**。
//
// URL 里的**用户名也算秘密**：`https://user:token@host/` 的
// user 段经常被塞进令牌（有些服务用「令牌当用户名」的方案）。
func CollectSecrets(server ServerDef) []string {
	found := make([]string, 0, 8)

	// env
	for key, value := range server.Env {
		if value != "" && IsSensitiveEnvName(key) {
			found = append(found, value)
		}
	}

	// URL
	if server.URL != "" {
		if parsed, err := url.Parse(server.URL); err == nil {
			if password, exists := parsed.User.Password(); exists && password != "" {
				found = append(found, password)
			}
			if username := parsed.User.Username(); username != "" {
				found = append(found, username)
			}
			for queryKey, values := range parsed.Query() {
				if _, sensitive := MCPSensitiveQueryKeys[strings.ToLower(queryKey)]; !sensitive {
					continue
				}
				for _, value := range values {
					if value != "" {
						found = append(found, value)
					}
				}
			}
		}
	}

	// args
	found = append(found, collectArgSecrets(server.Args)...)

	// 去重 + 过滤 + 降序
	out := make([]string, 0, len(found))
	seen := make(map[string]struct{}, len(found))
	for _, value := range found {
		trimmed := strings.TrimSpace(value)
		if len([]rune(trimmed)) < MCPMinSecretLen {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.SliceStable(out, func(left, right int) bool {
		return len([]rune(out[left])) > len([]rune(out[right]))
	})
	return out
}

// collectArgSecrets 从命令行参数里收集秘密。
//
// **两种形式**：
//
//	`--token=abc123`  → 等号后的部分
//	`--token abc123`  → **下一项**
//
// 第二种要小心越界：`--token` 出现在最后一项时没有值可取。
func collectArgSecrets(args []string) []string {
	found := make([]string, 0, 4)

	for index, item := range args {
		lowered := strings.ToLower(item)

		// **等号形式**
		for _, flag := range MCPSensitiveFlags {
			prefix := flag + "="
			if !strings.HasPrefix(lowered, prefix) {
				continue
			}
			if value := item[len(prefix):]; value != "" {
				found = append(found, value)
			}
		}

		// **下一项形式**
		for _, flag := range MCPSensitiveFlags {
			if lowered != flag {
				continue
			}
			if index+1 >= len(args) {
				continue
			}
			if next := args[index+1]; next != "" {
				found = append(found, next)
			}
			break
		}
	}
	return found
}

// RedactSecrets 把文本里的秘密替换成占位符。
//
// 对应 `redact`。**依赖调用方传入已按长度降序排好的列表**
// （`CollectSecrets` 就是这么返回的）——顺序错了会漏掉长秘密
// 的尾部。
func RedactSecrets(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	out := text
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if !strings.Contains(out, secret) {
			continue
		}
		out = strings.ReplaceAll(out, secret, MCPCredentialPlaceholder)
	}
	return out
}

// SafeServerLabel 返回一个可以安全记日志的服务器标签。
//
// 对应 `safe_label`。**URL 部分去掉 userinfo 与 query**：
//
//	`https://user:pw@host:8080/path?token=x`
//	→ `https://host:8080/path`
//
// 这两处正是秘密所在。保留 scheme / host / port / path 让
// 标签仍然可辨识。
func SafeServerLabel(server ServerDef) string {
	name := server.Name
	if name == "" {
		name = "<unnamed>"
	}
	if server.URL == "" {
		return name
	}
	parsed, err := url.Parse(server.URL)
	if err != nil {
		return name
	}

	netloc := parsed.Hostname()
	if netloc == "" {
		return name
	}
	if port := parsed.Port(); port != "" {
		netloc = netloc + ":" + port
	}
	clean := url.URL{Scheme: parsed.Scheme, Host: netloc, Path: parsed.Path}
	return name + " (" + clean.String() + ")"
}

// ProjectStdioEnv 构造 stdio 子进程的环境变量。
//
// 对应 `project_stdio_env`。**声明的覆盖基线的**，且
// **只接受字符串键值**。
//
// 非字符串值丢弃而不是字符串化：把一个 `{"a": {"b": 1}}`
// 结构化成环境变量会让子进程收到 `map[b:1]` 这种垃圾，而
// 那可能被误当成一个配置值。
func ProjectStdioEnv(server ServerDef, baseEnv map[string]string) map[string]string {
	env := make(map[string]string, len(baseEnv)+len(server.Env))
	for key, value := range baseEnv {
		env[key] = value
	}
	for key, value := range server.Env {
		if key == "" {
			continue
		}
		env[key] = value
	}
	return env
}

// ---------- 全局秘密注册表 ----------

// mcpSecretRegistry 是全局秘密集合。
//
// **需要注册表的原因**：有些秘密是在运行期才拿到的（比如
// OAuth 拿到的 access token），而它们并不出现在 `ServerDef`
// 里。注册之后 `RedactRegistered` 就能把它们也摘掉。
type mcpSecretRegistry struct {
	mutex   sync.RWMutex
	secrets map[string]struct{}
}

var mcpSecrets = &mcpSecretRegistry{secrets: map[string]struct{}{}}

// RegisterMCPSecerets 登记一批秘密值。
//
// 对应 `register_secrets`。**返回新增的条数**——调用方据此
// 判断要不要重建索引。
//
// 接受单个字符串或字符串集合。短于 `MCPMinSecretLen` 的丢弃，
// 重复的不计数。
func RegisterMCPSecrets(values any) int {
	if values == nil {
		return 0
	}

	candidates := make([]string, 0, 4)
	switch typed := values.(type) {
	case string:
		candidates = append(candidates, typed)
	case []string:
		candidates = append(candidates, typed...)
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok {
				candidates = append(candidates, text)
			}
		}
	default:
		// **其他类型直接忽略**
		return 0
	}

	added := 0
	mcpSecrets.mutex.Lock()
	defer mcpSecrets.mutex.Unlock()
	for _, value := range candidates {
		trimmed := strings.TrimSpace(value)
		if len([]rune(trimmed)) < MCPMinSecretLen {
			continue
		}
		if _, exists := mcpSecrets.secrets[trimmed]; exists {
			continue
		}
		mcpSecrets.secrets[trimmed] = struct{}{}
		added++
	}
	return added
}

// RegisteredMCPSecrets 返回已登记的秘密，**按长度降序**。
func RegisteredMCPSecrets() []string {
	mcpSecrets.mutex.RLock()
	defer mcpSecrets.mutex.RUnlock()

	out := make([]string, 0, len(mcpSecrets.secrets))
	for secret := range mcpSecrets.secrets {
		out = append(out, secret)
	}
	sort.SliceStable(out, func(left, right int) bool {
		return len([]rune(out[left])) > len([]rune(out[right]))
	})
	return out
}

// ResetRegisteredMCPSecrets 清空注册表。
//
// **主要给测试用**。生产代码里不该调用它——清空之后此前登记
// 的秘密就不再被脱敏了。
func ResetRegisteredMCPSecrets() {
	mcpSecrets.mutex.Lock()
	defer mcpSecrets.mutex.Unlock()
	mcpSecrets.secrets = map[string]struct{}{}
}

// RedactRegistered 用注册表里的秘密脱敏。
//
// 这是 `RedactSecrets` 的便捷封装：调用方不必自己管列表。
func RedactRegistered(text string) string {
	return RedactSecrets(text, RegisteredMCPSecrets())
}

// ---------- 描述 ----------

// DescribeSecretCollection 返回秘密收集结果的一行描述。
//
// **只报条数，不报内容**——这个方法本身就可能出现在日志里。
func DescribeSecretCollection(secrets []string) string {
	if len(secrets) == 0 {
		return "mcp secrets: none"
	}
	total := 0
	for _, secret := range secrets {
		total += len([]rune(secret))
	}
	return fmt.Sprintf("mcp secrets: %d found, %d chars total", len(secrets), total)
}
