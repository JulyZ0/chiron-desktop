package diagnostics

import "sort"

type Status string

const (
	StatusOK      Status = "ok"
	StatusWarn    Status = "warn"
	StatusFail    Status = "fail"
	StatusSkipped Status = "skipped"
)

type Check struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Category    string `json:"category"`
	Status      Status `json:"status"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation,omitempty"`
}

const (
	CategoryConfig     = "config"
	CategoryDependency = "dependency"
	CategoryCapability = "capability"
)

type Report struct {
	GeneratedAt int64          `json:"generated_at"`
	Status      Status         `json:"status"`
	Counts      map[string]int `json:"counts"`
	Checks      []Check        `json:"checks"`
}

func Summarize(checks []Check) Status {
	if len(checks) == 0 {
		return StatusSkipped
	}
	allSkipped := true
	anyWarn := false
	for _, c := range checks {
		switch c.Status {
		case StatusFail:
			return StatusFail
		case StatusWarn:
			anyWarn = true
			allSkipped = false
		case StatusOK:
			allSkipped = false
		case StatusSkipped:
		}
	}
	if allSkipped {
		return StatusSkipped
	}
	if anyWarn {
		return StatusWarn
	}
	return StatusOK
}

func Build(checks []Check, generatedAt int64) Report {
	ordered := make([]Check, len(checks))
	copy(ordered, checks)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Category != ordered[j].Category {
			return categoryRank(ordered[i].Category) < categoryRank(ordered[j].Category)
		}
		return ordered[i].ID < ordered[j].ID
	})

	counts := map[string]int{
		string(StatusOK): 0, string(StatusWarn): 0,
		string(StatusFail): 0, string(StatusSkipped): 0,
	}
	for _, c := range ordered {
		counts[string(c.Status)]++
	}
	return Report{
		GeneratedAt: generatedAt,
		Status:      Summarize(ordered),
		Counts:      counts,
		Checks:      ordered,
	}
}

func categoryRank(c string) int {
	switch c {
	case CategoryDependency:
		return 0
	case CategoryConfig:
		return 1
	default:
		return 2
	}
}

type ConfigFacts struct {
	AppSecretSet   bool
	AppSecretLen   int
	JWTSecretSet   bool
	InternalSet    bool
	DegradedMode   bool
	StorageBackend string
	S3Endpoint     string
	S3Bucket       string
	S3AccessKey    bool
	S3SecretKey    bool
	MetricsToken   bool
	PublicBaseURL  string
	CookieSecure   bool
}

func CheckConfig(f ConfigFacts) []Check {
	var out []Check
	add := func(id, title, cat string, st Status, detail, fix string) {
		out = append(out, Check{ID: id, Title: title, Category: cat, Status: st, Detail: detail, Remediation: fix})
	}

	switch {
	case !f.AppSecretSet:
		add("config.app_secret", "APP_SECRET 已设置", CategoryConfig, StatusFail,
			"APP_SECRET 未设置。它是唯一根密钥（派生 JWT_SECRET / INTERNAL_TOKEN 并加密后台配置），缺失时无法启动。",
			"设置一个 ≥32 字符的随机串；多副本必须完全一致。")
	case f.AppSecretLen < 32:
		add("config.app_secret", "APP_SECRET 已设置", CategoryConfig, StatusFail,
			"APP_SECRET 长度不足 32（当前长度见 detail 证据），启动校验会拒绝。",
			"换一个 ≥32 字符的随机串。注意：更换会导致已加密的后台配置无法解密。")
	default:
		add("config.app_secret", "APP_SECRET 已设置", CategoryConfig, StatusOK,
			"已设置且长度达标。", "")
	}

	if !f.JWTSecretSet || !f.InternalSet {
		add("config.derived_secrets", "派生密钥（JWT / INTERNAL）", CategoryConfig, StatusOK,
			"未显式设置时会从 APP_SECRET 派生 —— 这是预期行为，不是问题。", "")
	} else {
		add("config.derived_secrets", "派生密钥（JWT / INTERNAL）", CategoryConfig, StatusOK,
			"已显式设置：多副本必须完全一致，否则跨副本签发/校验会失败。", "")
	}

	if f.DegradedMode {
		add("config.degraded_mode", "DEGRADED_MODE", CategoryConfig, StatusWarn,
			"DEGRADED_MODE=true：Redis 不可用时不再拒绝启动，改为进程内降级。",
			"仅单机开发使用。多副本部署请置回 false —— 否则各副本的会话/限流/事件不一致。")
	} else {
		add("config.degraded_mode", "DEGRADED_MODE", CategoryConfig, StatusOK,
			"未开启：Redis 等依赖不可用时会拒绝启动（fail-closed）。", "")
	}

	if f.StorageBackend == "s3" {
		var missing []string
		if f.S3Endpoint == "" {
			missing = append(missing, "S3_ENDPOINT")
		}
		if f.S3Bucket == "" {
			missing = append(missing, "S3_BUCKET")
		}
		if !f.S3AccessKey {
			missing = append(missing, "S3_ACCESS_KEY")
		}
		if !f.S3SecretKey {
			missing = append(missing, "S3_SECRET_KEY")
		}
		if len(missing) > 0 {
			add("config.storage_s3", "对象存储（S3）", CategoryConfig, StatusFail,
				"STORAGE_BACKEND=s3，但缺少："+join(missing)+"。",
				"补齐这些变量（云厂商 S3 端点填**纯 host**，不带 scheme）。缺任一项都会在真正上传时失败。")
		} else {
			add("config.storage_s3", "对象存储（S3）", CategoryConfig, StatusOK,
				"S3 端点/桶/凭据齐全。", "")
		}
	} else {
		add("config.storage_s3", "对象存储（S3）", CategoryConfig, StatusOK,
			"STORAGE_BACKEND="+orDash(f.StorageBackend)+"（非 S3，使用本地存储）。", "")
	}

	if f.PublicBaseURL != "" && !f.CookieSecure {
		add("config.cookie_secure", "Cookie Secure 与部署协议", CategoryConfig, StatusWarn,
			"PUBLIC_BASE_URL 是 https，但 CookieSecure 未生效。",
			"检查 PUBLIC_BASE_URL 协议是否被正确推导；https 下 Cookie 不 Secure 会被浏览器拒收。")
	} else {
		add("config.cookie_secure", "Cookie Secure 与部署协议", CategoryConfig, StatusOK,
			"与部署协议一致。", "")
	}

	return out
}

type Dep struct {
	ID      string
	Title   string
	Reached bool
	Detail  string
	Fix     string
}

func CheckDependencies(deps []Dep) []Check {
	var out []Check
	for _, d := range deps {
		st := StatusOK
		fix := ""
		if !d.Reached {
			st = StatusFail
			fix = d.Fix
		}
		out = append(out, Check{
			ID: d.ID, Title: d.Title, Category: CategoryDependency,
			Status: st, Detail: d.Detail, Remediation: fix,
		})
	}
	return out
}

type Capability struct {
	ID     string
	Title  string
	Status Status
	Detail string
	Fix    string
}

func CheckCapabilities(caps []Capability) []Check {
	var out []Check
	for _, c := range caps {
		out = append(out, Check{
			ID: c.ID, Title: c.Title, Category: CategoryCapability,
			Status: c.Status, Detail: c.Detail, Remediation: c.Fix,
		})
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "(未设置)"
	}
	return s
}

func join(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}
