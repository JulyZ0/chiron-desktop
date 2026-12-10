package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 策略层（见 docs/plans.md §5.12.3）。
//
// 核心一句：**物理可用 ≠ 策略允许**。目录还在磁盘上、文件完整、校验通过，
// 都可能因为管理员禁用而不能执行。所以策略必须在"解析"和"执行前"两处都生效。

// PolicyState 是策略条目状态。
type PolicyState string

// 策略状态取值。
const (
	// PolicyAllowed 是白名单（空列表表示"不限"）。
	PolicyAllowed PolicyState = "allowed"
	// PolicyDisabled 是禁用（**优先于** allowed）。
	PolicyDisabled PolicyState = "disabled"
	// PolicyRequiredMin 是安全基线最低版本。
	PolicyRequiredMin PolicyState = "required_min"
)

// PolicyRule 是一条策略。
type PolicyRule struct {
	TenantID string      `json:"tenant_id,omitempty"`
	Kind     Kind        `json:"kind"`
	Version  string      `json:"version"`
	State    PolicyState `json:"state"`
	// Note 会显示给用户（为什么被禁）。
	Note string `json:"note,omitempty"`
}

// Policy 是一份下发的策略集合。
type Policy struct {
	// TenantID 是这份策略的租户（空表示全局）。
	TenantID string       `json:"tenant_id,omitempty"`
	Rules    []PolicyRule `json:"rules"`
	// UpdatedAt 是服务端生成时间（用于判断新旧）。
	UpdatedAt string `json:"updated_at,omitempty"`
	// FetchedAt 是本地缓存写入时间。
	FetchedAt string `json:"fetched_at,omitempty"`
}

// PolicySchema 是策略缓存文件版本。
const PolicySchema = 1

// PolicyFileName 是策略缓存文件名（放在 runtimes/ 下，与索引/状态同级）。
const PolicyFileName = "policy.json"

// policyCacheEnvelope 是磁盘格式（带 schema）。
type policyCacheEnvelope struct {
	Schema int    `json:"schema"`
	Policy Policy `json:"policy"`
}

// PolicyPath 返回策略缓存路径。
func (l Layout) PolicyPath() string { return filepath.Join(l.Root(), PolicyFileName) }

// ParsePolicy 解析策略。
//
// 严格校验 state：未知状态直接拒绝。策略是"限制能力"的东西，
// 猜一个未知状态的语义（放行还是拒绝）都可能出事。
func ParsePolicy(raw []byte) (Policy, error) {
	var envelope policyCacheEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Policy{}, fmt.Errorf("策略不是合法 JSON：%w", err)
	}
	if envelope.Schema != PolicySchema {
		return Policy{}, fmt.Errorf("策略 schema=%d，本构建只支持 %d",
			envelope.Schema, PolicySchema)
	}
	policy := envelope.Policy
	for index := range policy.Rules {
		rule := &policy.Rules[index]
		if _, err := ParseKind(string(rule.Kind)); err != nil {
			return Policy{}, fmt.Errorf("策略第 %d 条：%w", index+1, err)
		}
		switch rule.State {
		case PolicyAllowed, PolicyDisabled, PolicyRequiredMin:
		default:
			return Policy{}, fmt.Errorf("策略第 %d 条：未知状态 %q", index+1, rule.State)
		}
	}
	policy.normalize()
	return policy, nil
}

// normalize 排序，保证同一内容序列化稳定。
func (p *Policy) normalize() {
	sort.Slice(p.Rules, func(a, b int) bool {
		left, right := p.Rules[a], p.Rules[b]
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.State != right.State {
			return left.State < right.State
		}
		return CompareVersions(left.Version, right.Version) < 0
	})
}

// ReadPolicy 读策略缓存。
//
// 返回值 `found=false` 表示**从未下发过策略**（首次运行）。这与
// "下发过、现在离线"必须区分：前者只能放行（否则新机器装不上任何东西），
// 后者要沿用最后一次策略（否则禁用能被"拔网线"绕过）。
func ReadPolicy(layout Layout) (Policy, bool, error) {
	raw, err := os.ReadFile(layout.PolicyPath())
	if err != nil {
		if os.IsNotExist(err) {
			return Policy{}, false, nil
		}
		return Policy{}, false, fmt.Errorf("读策略缓存失败：%w", err)
	}
	policy, parseErr := ParsePolicy(raw)
	if parseErr != nil {
		// 缓存坏了：当作"没有策略"，但要报告——不能让损坏的缓存永久拦住安装。
		return Policy{}, false, parseErr
	}
	return policy, true, nil
}

// WritePolicy 原子写策略缓存。
func WritePolicy(layout Layout, policy Policy) error {
	policy.normalize()
	policy.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	envelope := policyCacheEnvelope{Schema: PolicySchema, Policy: policy}
	raw, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化策略失败：%w", err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(layout.Root(), 0o755); err != nil {
		return fmt.Errorf("建 runtimes 目录失败：%w", err)
	}
	target := layout.PolicyPath()
	staging, err := os.CreateTemp(layout.Root(), ".policy-*.tmp")
	if err != nil {
		return fmt.Errorf("建临时策略文件失败：%w", err)
	}
	stagingPath := staging.Name()
	if _, err := staging.Write(raw); err != nil {
		_ = staging.Close()
		_ = os.Remove(stagingPath)
		return fmt.Errorf("写临时策略文件失败：%w", err)
	}
	if err := staging.Close(); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("关闭临时策略文件失败：%w", err)
	}
	if err := os.Rename(stagingPath, target); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("落盘策略文件失败：%w", err)
	}
	return nil
}

// Blocker 描述"某版本为什么不能用"。
type Blocker struct {
	Kind    Kind
	Version string
	Reason  string
}

// Blocked 判断某 kind+version 是否被禁用，返回原因。
//
// 规则：`disabled` 精确匹配优先于一切；此外若该 kind 有 `required_min` 且
// version 低于它，也算受阻（安全基线）。
func (p Policy) Blocked(kind Kind, version string) (bool, string) {
	for _, rule := range p.Rules {
		if rule.Kind != kind || rule.State != PolicyDisabled {
			continue
		}
		if rule.Version == "" || rule.Version == version {
			reason := rule.Note
			if reason == "" {
				reason = "已被管理员禁用"
			}
			return true, reason
		}
	}
	minimum := p.MinimumVersion(kind)
	if minimum != "" && CompareVersions(version, minimum) < 0 {
		return true, fmt.Sprintf("低于安全基线 %s", minimum)
	}
	return false, ""
}

// MinimumVersion 返回某 kind 的最低版本（空表示没有基线）。
func (p Policy) MinimumVersion(kind Kind) string {
	minimum := ""
	for _, rule := range p.Rules {
		if rule.Kind != kind || rule.State != PolicyRequiredMin || rule.Version == "" {
			continue
		}
		if minimum == "" || CompareVersions(rule.Version, minimum) > 0 {
			minimum = rule.Version
		}
	}
	return minimum
}

// AllowedVersions 过滤掉被禁/低于基线的版本；`allowed` 非空时再取交集。
//
// 顺序保留（调用方看到的是"可用版本升序"，与之前一致）。
func (p Policy) AllowedVersions(kind Kind, available []string) []string {
	whitelist := map[string]struct{}{}
	hasWhitelist := false
	for _, rule := range p.Rules {
		if rule.Kind == kind && rule.State == PolicyAllowed && rule.Version != "" {
			whitelist[rule.Version] = struct{}{}
			hasWhitelist = true
		}
	}
	out := make([]string, 0, len(available))
	for _, version := range available {
		if blocked, _ := p.Blocked(kind, version); blocked {
			continue
		}
		if hasWhitelist {
			if _, ok := whitelist[version]; !ok {
				continue
			}
		}
		out = append(out, version)
	}
	return out
}

// BlockedMap 生成 `VerifyLock` 需要的形状（kind → version → 是否禁用）。
func (p Policy) BlockedMap(available map[Kind][]string) map[Kind]map[string]bool {
	out := map[Kind]map[string]bool{}
	for kind, versions := range available {
		for _, version := range versions {
			if blocked, _ := p.Blocked(kind, version); blocked {
				if out[kind] == nil {
					out[kind] = map[string]bool{}
				}
				out[kind][version] = true
			}
		}
	}
	return out
}

// ErrRuntimeBlocked 表示版本被策略禁用。
var ErrRuntimeBlocked = fmt.Errorf("runtime blocked by policy")

// BlockedError 是带上下文的禁用错误。
type BlockedError struct {
	Kind      Kind
	Version   string
	Reason    string
	Available []string
}

// Error 实现 error，并给出可执行的替代方案。
func (e BlockedError) Error() string {
	alternatives := ""
	if len(e.Available) > 0 {
		alternatives = fmt.Sprintf("；可用版本：%s", strings.Join(sortedVersions(e.Available), " / "))
	}
	return fmt.Sprintf("%s %s 不能使用（%s）%s", e.Kind, e.Version, e.Reason, alternatives)
}

// Unwrap 让 errors.Is(err, ErrRuntimeBlocked) 成立。
func (e BlockedError) Unwrap() error { return ErrRuntimeBlocked }

// ResolveConstrained 先按策略过滤可用版本，再做约束解析。
//
// 这是"解析"侧的策略生效点：**被禁的版本根本不会进入候选集**，
// 所以不会出现"解出来一个不能用"的情况。
func (p Policy) ResolveConstrained(kind Kind, constraint Constraint, available []string, lts []string) (string, error) {
	filtered := p.AllowedVersions(kind, available)
	if len(filtered) == 0 {
		// 区分"本来就没有"与"全被禁"——两者的下一步动作完全不同。
		if len(available) > 0 {
			reasons := make([]string, 0, len(available))
			for _, version := range available {
				if blocked, reason := p.Blocked(kind, version); blocked {
					reasons = append(reasons, version+"（"+reason+"）")
				}
			}
			return "", BlockedError{
				Kind: kind, Version: strings.Join(sortedVersions(available), "/"),
				Reason: "全部可用版本都被策略禁用：" + strings.Join(reasons, "；"),
			}
		}
		return "", fmt.Errorf("%s 没有任何可用版本（约束 %q）", kind, constraint.Raw())
	}
	resolved, err := Resolve(constraint, filtered, lts)
	if err != nil {
		return "", err
	}
	// 双保险：解出来的版本再查一次（防止 future 的过滤漏洞）。
	if blocked, reason := p.Blocked(kind, resolved); blocked {
		return "", BlockedError{Kind: kind, Version: resolved, Reason: reason, Available: filtered}
	}
	return resolved, nil
}
