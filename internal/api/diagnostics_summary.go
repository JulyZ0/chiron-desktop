package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
)

const (
	diagStateOK      = "ok"
	diagStateWarn    = "warn"
	diagStateError   = "error"
	diagStateUnknown = "unknown"
)

const (
	diagSchemaTimeout     = 3 * time.Second
	diagCheckpointTimeout = 5 * time.Second
	diagTablesTimeout     = 4 * time.Second
	diagKnowledgeTimeout  = 12 * time.Second
	diagDepsTimeout       = 10 * time.Second
)

type DiagSummaryCheck struct {
	Key    string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

type DiagSummaryResponse struct {
	GeneratedAt int64              `json:"generated_at"`
	Status      string             `json:"status"`
	Counts      map[string]int     `json:"counts"`
	Checks      []DiagSummaryCheck `json:"checks"`
}

func (h *AdminHandler) GetDiagnosticsSummary(w http.ResponseWriter, r *http.Request) {
	checks := []DiagSummaryCheck{
		h.checkSchema(r.Context()),
		h.checkTables(r.Context()),
		h.checkKnowledge(r.Context()),
		h.checkCheckpoints(r.Context(), auth.GetClaims(r.Context())),
		h.checkDeps(r.Context()),
	}
	OK(w, buildDiagSummary(checks, time.Now().Unix()))
}

func (h *AdminHandler) checkSchema(ctx context.Context) DiagSummaryCheck {
	if db.Pool == nil {
		return schemaItem("", "", false, errDiagnosticsNoDB)
	}
	ctx, cancel := context.WithTimeout(ctx, diagSchemaTimeout)
	defer cancel()
	expected, actual, match, err := db.CheckSchemaVersion(ctx)
	return schemaItem(expected, actual, match, err)
}

func migrationsDirDisplay() string {
	if dir := db.MigrationsDir(); dir != "" {
		return dir
	}
	return "<未找到；已查 " + strings.Join(config.ResourceRoots(), ", ") + ">" +
		"（可用 MIGRATIONS_DIR 或 CHIRON_RESOURCES_DIR 指定）"
}

func schemaItem(expected, actual string, match bool, err error) DiagSummaryCheck {
	item := DiagSummaryCheck{
		Key:    "schema",
		Title:  "Schema 版本",
		Status: diagStateUnknown,
	}
	switch {
	case errors.Is(err, errDiagnosticsNoDB):
		item.Detail = "数据库连接池未初始化，无法比对 schema 版本"
		item.Fix = "检查 POSTGRES_DSN 与数据库可达性；库没起来时所有依赖库的检查都会是未知。"
		return item
	case err != nil && expected == "":
		item.Detail = "无法解析迁移 head（目录：" + migrationsDirDisplay() + "）：" + truncErr(err, 200)
		item.Fix = "确认 MIGRATIONS_DIR 指向 migrations/versions，或 CHIRON_RESOURCES_DIR 指向安装包的 resources 目录，且迁移链只有一个 head（不要分叉）。"
		return item
	case err != nil:
		item.Detail = fmt.Sprintf("读取 alembic_version 失败（期望 head %s）：%s", expected, truncErr(err, 200))
		item.Fix = "确认库可达且当前账号能读 alembic_version；必要时执行 `alembic upgrade head`。"
		return item
	case actual == "":
		item.Status = diagStateError
		item.Detail = fmt.Sprintf("数据库从未迁移（期望 head %s，alembic_version 不存在或为空）", expected)
		item.Fix = "执行 `python -m alembic -c alembic.ini upgrade head` —— 应用自身不执行迁移。"
		return item
	case !match:
		item.Status = diagStateError
		item.Detail = fmt.Sprintf("版本不一致：期望 head %s，实际 %s", expected, actual)
		item.Fix = "执行 `python -m alembic -c alembic.ini upgrade head` 把 schema 升到 head。"
		return item
	default:
		item.Status = diagStateOK
		item.Detail = fmt.Sprintf("schema 版本 %s，与代码期望的 head 一致", actual)
		return item
	}
}

type engineTablesResult struct {
	Checked       bool     `json:"checked"`
	RequiredCount int      `json:"required_count"`
	PresentCount  int      `json:"present_count"`
	Missing       []string `json:"missing"`
	MissingCount  int      `json:"missing_count"`
	Detail        string   `json:"detail"`
}

// checkTables 校验必需数据表是否齐全。
//
// **Go 原生**——不再走 `pythonClient.GetJSON("/internal/diagnostics/tables")`。
//
// 判定逻辑与 Python 的 `diagnostics_tables` 等价，只是查法不同：
//
//	Python：列出 `information_schema.tables` 里所有 public 表，
//	        再与 `REQUIRED_TABLES` 对比得到 missing
//	Go：    `db.CheckMissingTables` 用 `to_regclass` 逐个查，直接得到 missing
//
// 两者得到的 `missing` 集合相同，而 `present_count` 用
// `len(required) - len(missing)` 算，与 Python 一致。
//
// **一个已知差异**：Python 的失败分支返回的是 `"present": []`
// 而不是 `"present_count": 0`（看上去是源实现的笔误）。本端只被
// `tablesItem` 消费，它读的是 `Checked` 与 `Detail`，所以这个差异不影响
// 诊断结果。
func (h *AdminHandler) checkTables(ctx context.Context) DiagSummaryCheck {
	ctx, cancel := context.WithTimeout(ctx, diagTablesTimeout)
	defer cancel()

	requiredCount := len(db.RequiredTables)
	missing, err := db.CheckMissingTables(ctx)
	if err != nil {
		// **读不到就是 checked=false**，与 Python 的 catch 分支一致
		return tablesItem(engineTablesResult{
			Checked:       false,
			RequiredCount: requiredCount,
			Detail:        "无法读取 information_schema: " + err.Error(),
		}, nil)
	}

	// **nil 切片会序列化成 `null`，而 Python 输出 `[]`**。这里强制
	// 空切片，让两边的 JSON 形状一致（诊断页面可能直接展示这个数组）。
	if missing == nil {
		missing = []string{}
	}

	detail := ""
	if len(missing) > 0 {
		detail = "缺少表，请先执行 alembic upgrade head"
	}
	return tablesItem(engineTablesResult{
		Checked:       true,
		RequiredCount: requiredCount,
		PresentCount:  requiredCount - len(missing),
		Missing:       missing,
		MissingCount:  len(missing),
		Detail:        detail,
	}, nil)
}

func tablesItem(res engineTablesResult, err error) DiagSummaryCheck {
	item := DiagSummaryCheck{
		Key:    "tables",
		Title:  "必需数据表",
		Status: diagStateUnknown,
	}
	switch {
	case err != nil:
		item.Detail = "引擎未启动或无法读取必需表清单：" + truncErr(err, 200)
		item.Fix = "启动 Python 引擎后重试；引擎启动日志会直接列出缺失表名。"
		return item
	case !res.Checked:
		item.Detail = "引擎无法校验必需表：" + strings.TrimSpace(res.Detail)
		item.Fix = "确认引擎能连上同一个数据库（POSTGRES_DSN），然后重试。"
		return item
	case res.MissingCount > 0 || len(res.Missing) > 0:
		item.Status = diagStateError
		item.Detail = fmt.Sprintf("缺少 %d 张必需表：%s",
			maxOf(len(res.Missing), res.MissingCount), strings.Join(res.Missing, ", "))
		item.Fix = "执行 `python -m alembic -c alembic.ini upgrade head`；应用不建表。"
		return item
	default:
		item.Status = diagStateOK
		item.Detail = fmt.Sprintf("%d 张必需表齐全", res.RequiredCount)
		return item
	}
}

// engineKnowledgeProbe 是一次探测的结果。
//
// 单独命名而不用匿名结构：`checkKnowledge` 需要构造它，
// 匿名结构无法在函数里方便地指向。
type engineKnowledgeProbe struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code"`
	Detail     string `json:"detail"`
}

type engineKnowledgeState struct {
	Mode              string                `json:"mode"`
	ServiceURL        string                `json:"service_url"`
	BootstrapURL      string                `json:"bootstrap_url"`
	UsingBootstrap    bool                  `json:"using_bootstrap"`
	BuiltinServiceURL string                `json:"builtin_service_url"`
	DefaultProvider   string                `json:"default_provider"`
	ServiceReady      bool                  `json:"service_ready"`
	ServiceDetail     string                `json:"service_detail"`
	Probe             *engineKnowledgeProbe `json:"probe"`
}

// checkKnowledge 校验知识库服务状态。
//
// **Go 原生**——不再走 `pythonClient.GetJSON("/v1/internal/knowledge-runtime?probe=true")`。
//
// Python 那个端点做三件事，这里逐一对应：
//
//	runtime.state()      → knowledge.NewRuntime + Apply + State()
//	_builtin_facts()     → knowledge.HealthCheck + DefaultProvider
//	_probe(url)          → knowledge.ProbeEndpoint
//
// **一个设计决定**：`Runtime` 每次都新建。
//
// Python 那边它是模块级单例，因为它靠 `hydrate()` 从网关拉配置（拉
// 一次缓存住）。Go 里网关就是自己，配置就在本地 settings 里，
// 每次读一遍更简单且不会出现「内存里的值与库里的值不一致」。
// 代价是每次诊断多一次 DB 查询——诊断接口不频繁，可接受。
//
// `service_status` 不填：`knowledgeItem` 消费的是 `ServiceReady` 与
// `ServiceDetail`，不看状态字符串。
func (h *AdminHandler) checkKnowledge(ctx context.Context) DiagSummaryCheck {
	ctx, cancel := context.WithTimeout(ctx, diagKnowledgeTimeout)
	defer cancel()

	builtinURL := strings.TrimRight(strings.TrimSpace(os.Getenv("KNOWLEDGE_SERVICE_URL")), "/")

	// **1. 运行时状态**
	runtime := knowledge.NewRuntime(builtinURL)
	if h.settingsStore != nil {
		if stored, loadErr := h.settingsStore.LoadConfig(ctx, knowledge.KnowledgeCategory); loadErr == nil {
			// **配置不合法时 Apply 返回 false，Runtime 保持初始值**
			runtime.Apply(stored)
		}
	}
	state := runtime.State()

	// **2. 内置服务事实**
	internalToken := h.cfg.InternalToken
	health := knowledge.HealthCheck(knowledge.RemoteConfig{
		Mode:          knowledge.ProviderSelfhosted,
		BaseURL:       builtinURL,
		InternalToken: internalToken,
	})

	out := engineKnowledgeState{
		Mode:              state.Mode,
		ServiceURL:        state.ServiceURL,
		BootstrapURL:      state.BootstrapURL,
		UsingBootstrap:    state.UsingBootstrap,
		BuiltinServiceURL: builtinURL,
		DefaultProvider:   knowledge.DefaultProvider(builtinURL),
		ServiceReady:      health.OK,
		ServiceDetail:     health.Detail,
	}

	// **3. 探测当前生效地址**
	//
	// Python 打的也是 `state["service_url"]`（当前生效），不是
	// `builtin_service_url`（配置的内置地址）。两者可能不同。
	target := strings.TrimSpace(state.ServiceURL)
	if target == "" {
		out.Probe = &engineKnowledgeProbe{OK: false, Detail: "未配置索引服务地址"}
	} else {
		outcome := knowledge.ProbeEndpoint(ctx, target, internalToken, knowledge.ProbeTimeout)
		out.Probe = &engineKnowledgeProbe{
			OK:         outcome.OK,
			StatusCode: outcome.StatusCode,
			Detail:     outcome.Detail,
		}
	}

	return knowledgeItem(out, nil)
}

func knowledgeItem(st engineKnowledgeState, err error) DiagSummaryCheck {
	item := DiagSummaryCheck{
		Key:    "knowledge",
		Title:  "知识库服务",
		Status: diagStateUnknown,
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			item.Status = diagStateWarn
			item.Detail = fmt.Sprintf("知识库状态读取超时（%s 内未返回，检索服务可能不可达）", diagKnowledgeTimeout)
			item.Fix = "确认知识库检索服务（内置 pageindex）已启动且引擎侧可达，或在「知识库」页调整地址。"
			return item
		}
		item.Detail = "知识库服务未启动（引擎不可达，无法读取知识库状态）：" + truncErr(err, 200)
		item.Fix = "启动 Python 引擎后重试；引擎未启动时建库、检索、索引都不会工作。"
		return item
	}

	addr := firstNonEmpty(st.ServiceURL, st.BuiltinServiceURL)
	provider := firstNonEmpty(st.DefaultProvider, "（未配置）")
	mode := firstNonEmpty(st.Mode, "unknown")

	switch {
	case addr == "":
		item.Status = diagStateWarn
		item.Detail = fmt.Sprintf("模式 %s，但未配置检索服务地址（默认 provider 为空）", mode)
		item.Fix = "在「知识库」页配置服务地址，或部署内置检索服务（KNOWLEDGE_SERVICE_URL）。"
		return item
	case st.Probe == nil:
		item.Status = diagStateWarn
		item.Detail = fmt.Sprintf("模式 %s，服务地址 %s，但引擎未返回探测结果", mode, addr)
		item.Fix = "检查「知识库」页配置后重试。"
		return item
	case !st.Probe.OK:
		item.Status = diagStateWarn
		item.Detail = fmt.Sprintf("模式 %s，服务地址 %s，探测失败：%s", mode, addr, probeDetail(st.Probe.Detail, st.Probe.StatusCode))
		item.Fix = "确认检索服务已启动且地址可达（引擎侧发起），或在「知识库」页切换模式/地址。"
		return item
	default:
		item.Status = diagStateOK
		item.Detail = fmt.Sprintf("模式 %s，服务地址 %s 可达，默认 provider %s", mode, addr, provider)
		if st.ServiceReady && st.ServiceDetail == "" {
			item.Detail += "（内置自托管就绪）"
		}
		return item
	}
}

type checkpointStats struct {
	Failed24h                    int64
	LastOKText                   string
	SessionsWithoutCheckpoints7d int64
	Tenant                       string
}

func (h *AdminHandler) checkCheckpoints(ctx context.Context, claims *auth.Claims) DiagSummaryCheck {
	if db.Pool == nil {
		return checkpointsItem(checkpointStats{}, errDiagnosticsNoDB)
	}
	ctx, cancel := context.WithTimeout(ctx, diagCheckpointTimeout)
	defer cancel()

	tenantID := int16(0)
	tenantLabel := "全平台"
	if claims != nil && claims.TenantID != 0 {
		tenantID = claims.TenantID
		tenantLabel = "租户 " + tenantStr(tenantID)
	}

	const q = `
SELECT
  (SELECT COUNT(*) FROM project_checkpoints c
    WHERE ($1::smallint = 0 OR c.tenant_id = $1::smallint)
      AND c.state <> 'ok'
      AND c.created_at > now() - interval '24 hours'),
  (SELECT COALESCE(to_char(MAX(c.created_at), 'YYYY-MM-DD HH24:MI'), '')
     FROM project_checkpoints c
    WHERE ($1::smallint = 0 OR c.tenant_id = $1::smallint)
      AND c.state = 'ok'),
  (SELECT COUNT(*) FROM (
     SELECT s.id AS sid, s.tenant_id AS tid FROM sessions s
      WHERE s.updated_at IS NOT NULL
        AND s.updated_at > now() - interval '7 days'
        AND ($1::smallint = 0 OR s.tenant_id = $1::smallint)
     UNION
     SELECT u.id AS sid, u.tenant_id AS tid FROM unified_sessions u
      WHERE u.updated_at IS NOT NULL
        AND u.updated_at > now() - interval '7 days'
        AND ($1::smallint = 0 OR u.tenant_id = $1::smallint)
   ) recent
   WHERE NOT EXISTS (
     SELECT 1 FROM project_checkpoints c
      WHERE c.session_id = recent.sid
        AND c.created_at > now() - interval '7 days'))`

	stats := checkpointStats{Tenant: tenantLabel}
	if err := db.Pool.QueryRow(ctx, q, tenantID).Scan(
		&stats.Failed24h, &stats.LastOKText, &stats.SessionsWithoutCheckpoints7d,
	); err != nil {
		return checkpointsItem(checkpointStats{Tenant: tenantLabel}, err)
	}
	return checkpointsItem(stats, nil)
}

func checkpointsItem(st checkpointStats, err error) DiagSummaryCheck {
	item := DiagSummaryCheck{
		Key:    "checkpoints",
		Title:  "检查点保护",
		Status: diagStateUnknown,
	}
	scope := st.Tenant
	if scope == "" {
		scope = "全平台"
	}
	if err != nil {
		if errors.Is(err, errDiagnosticsNoDB) {
			item.Detail = "数据库连接池未初始化，无法读取检查点"
			item.Fix = "检查 POSTGRES_DSN 与数据库可达性。"
			return item
		}
		item.Detail = "查询 project_checkpoints 失败：" + truncErr(err, 200)
		item.Fix = "若提示表/列不存在，先执行 `alembic upgrade head`；否则检查库连接与权限。"
		return item
	}

	parts := make([]string, 0, 3)
	parts = append(parts, fmt.Sprintf("%s：近 24h 失败 %d 条", scope, st.Failed24h))
	if st.LastOKText == "" {
		parts = append(parts, "从未成功建过检查点")
	} else {
		parts = append(parts, "最近成功 "+st.LastOKText)
	}
	parts = append(parts, fmt.Sprintf("近 7 天有活动但无检查点的会话 %d 个", st.SessionsWithoutCheckpoints7d))
	item.Detail = strings.Join(parts, "；")

	neverOK := st.LastOKText == ""
	switch {
	case st.Failed24h > 0 && neverOK:
		item.Status = diagStateError
		item.Fix = "确认引擎的 checkpoint_hooks 已启用（工作区绑定 git 仓库），并检查引擎日志里的 error_code。"
	case neverOK && st.SessionsWithoutCheckpoints7d > 0:
		item.Status = diagStateWarn
		item.Fix = "近 7 天没有任何检查点：确认项目已绑定 git 仓库、checkpoint 功能未被关闭。"
	case st.Failed24h > 0:
		item.Status = diagStateWarn
		item.Fix = "查看失败检查点的 error_code（时间线里可见）：常见是工作区未绑定 git 或仓库过大。"
	case st.SessionsWithoutCheckpoints7d > 0:
		item.Status = diagStateWarn
		item.Fix = "部分会话没有检查点：确认这些会话对应的项目已绑定 git 仓库。"
	default:
		item.Status = diagStateOK
	}
	return item
}

func (h *AdminHandler) checkDeps(ctx context.Context) DiagSummaryCheck {
	if h.pythonClient == nil {
		return depsItem(errEngineNotConfigured)
	}
	ctx, cancel := context.WithTimeout(ctx, diagDepsTimeout)
	defer cancel()
	var out map[string]any
	return depsItem(h.pythonClient.GetJSON(ctx, "/internal/deps/list", &out))
}

func depsItem(err error) DiagSummaryCheck {
	item := DiagSummaryCheck{
		Key:    "deps",
		Title:  "Python 依赖通道",
		Status: diagStateUnknown,
	}
	switch {
	case err == nil:
		item.Status = diagStateOK
		item.Detail = "引擎 /internal/deps/list 可达"
		return item
	case errors.Is(err, errEngineNotConfigured):
		item.Detail = "引擎客户端未配置，无法探测依赖通道"
		item.Fix = "配置引擎地址并启动 Python 引擎后重试。"
		return item
	case errors.Is(err, context.DeadlineExceeded):
		item.Status = diagStateWarn
		item.Detail = fmt.Sprintf("依赖接口在 %s 内未响应（pip list 可能较慢，不代表不可用）", diagDepsTimeout)
		item.Fix = "若「依赖管理」页能正常列出包，可忽略此项；否则检查引擎进程与 INTERNAL_TOKEN。"
		return item
	default:
		item.Status = diagStateWarn
		item.Detail = "引擎依赖接口不可达：" + truncErr(err, 200)
		item.Fix = "确认引擎已启动、INTERNAL_TOKEN 与网关一致（未配置时引擎会 fail-closed 返回 503）。"
		return item
	}
}

func buildDiagSummary(checks []DiagSummaryCheck, now int64) DiagSummaryResponse {
	counts := map[string]int{
		diagStateOK: 0, diagStateWarn: 0, diagStateError: 0, diagStateUnknown: 0,
	}
	worst := diagStateOK
	rank := map[string]int{
		diagStateOK: 0, diagStateUnknown: 1, diagStateWarn: 2, diagStateError: 3,
	}
	for i := range checks {
		status := checks[i].Status
		if status == "" {
			status = diagStateUnknown
			checks[i].Status = status
		}
		counts[status]++
		if rank[status] > rank[worst] {
			worst = status
		}
	}
	return DiagSummaryResponse{
		GeneratedAt: now,
		Status:      worst,
		Counts:      counts,
		Checks:      checks,
	}
}

var errDiagnosticsNoDB = errors.New("database pool not initialized")

var errEngineNotConfigured = errors.New("python engine client not configured")

func probeDetail(detail string, statusCode int) string {
	if s := strings.TrimSpace(detail); s != "" {
		return s
	}
	if statusCode > 0 {
		return fmt.Sprintf("HTTP %d", statusCode)
	}
	return "未知原因"
}

func maxOf(a, b int) int {
	if a > b {
		return a
	}
	return b
}
