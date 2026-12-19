package api

// admin_knowledge_local.go：后台「一键启动本地知识库」的启停接口。
//
// 为什么需要它：桌面版把 Python 引擎整体移除后，本地知识库服务
// （pageindex-service）既不在安装包里、也不再由 local-stack 拉起，
// 后台只能填一个外部地址——用户装好桌面版后没有任何入口把服务跑起来。
//
// 设计取舍：
//   - 接口只做**进程编排**，不碰数据库：运行态在内存里，重启即「未启动」。
//   - 失败一律 200 + ok:false + reason：前端要把原因原样显示出来，
//     500 会把「缺 Python」这种可修复的问题变成「服务端故障」。
//   - 权限跟同组接口一致：读用 platformRead、写用 platformWrite。

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
)

// adminLocalKnowledgeStatus 是 /v1/admin/knowledge/local/* 的响应体。
type adminLocalKnowledgeStatus struct {
	// OK 表示这次请求是否达到了目的（start 成功、stop 幂等完成、status 永远 true）。
	OK bool `json:"ok"`
	// State 是状态机取值：not_installed / stopped / starting / running / failed。
	State string `json:"state"`
	// Running 是 state == running 的便利字段。
	Running bool `json:"running"`
	// BaseURL 是就绪后的服务地址，前端把它填进「服务地址」输入框。
	BaseURL string `json:"base_url"`
	// Port / PID 便于排障。
	Port int `json:"port"`
	PID  int `json:"pid"`
	// Interpreter / InterpreterSource 说明用了解释器的哪个来源。
	Interpreter       string `json:"interpreter"`
	InterpreterSource string `json:"interpreter_source"`
	// ServiceDir / ServiceSource 说明用了哪份 pageindex-service 源码。
	ServiceDir    string `json:"service_dir"`
	ServiceSource string `json:"service_source"`
	// Reason 是给人看的原因（失败时非空）。
	Reason string `json:"reason"`
	// Detail 是子进程 stderr 尾巴。
	Detail string `json:"detail"`
	// StartedAt 是就绪时间。
	StartedAt string `json:"started_at"`
}

func toAdminLocalKnowledgeStatus(st knowledge.LocalServiceStatus) adminLocalKnowledgeStatus {
	return adminLocalKnowledgeStatus{
		OK:                st.State != knowledge.LocalServiceFailed && st.State != knowledge.LocalServiceNotInstalled,
		State:             st.State,
		Running:           st.Running,
		BaseURL:           st.BaseURL,
		Port:              st.Port,
		PID:               st.PID,
		Interpreter:       st.Interpreter,
		InterpreterSource: st.InterpreterSource,
		ServiceDir:        st.ServiceDir,
		ServiceSource:     st.ServiceSource,
		Reason:            st.Reason,
		Detail:            st.Detail,
		StartedAt:         st.StartedAt,
	}
}

// GetLocalKnowledgeStatus 是 GET /v1/admin/knowledge/local/status。
func (h *AdminHandler) GetLocalKnowledgeStatus(w http.ResponseWriter, _ *http.Request) {
	OK(w, toAdminLocalKnowledgeStatus(h.localKnowledgeService().Status()))
}

// StartLocalKnowledge 是 POST /v1/admin/knowledge/local/start。
//
// 同步等就绪（最多 45 秒）：接口返回时前端就能拿到可用的 base_url，
// 不需要再轮询。失败也返回 200，reason 里写清楚缺什么。
func (h *AdminHandler) StartLocalKnowledge(w http.ResponseWriter, r *http.Request) {
	status, err := h.localKnowledgeService().Start(r.Context())
	resp := toAdminLocalKnowledgeStatus(status)
	if err != nil {
		resp.OK = false
		if resp.Reason == "" {
			resp.Reason = err.Error()
		}
		slog.Warn("local knowledge service start failed", "state", resp.State, "reason", resp.Reason)
	}
	OK(w, resp)
}

// StopLocalKnowledge 是 POST /v1/admin/knowledge/local/stop（幂等）。
func (h *AdminHandler) StopLocalKnowledge(w http.ResponseWriter, r *http.Request) {
	status := h.localKnowledgeService().Stop(r.Context())
	resp := toAdminLocalKnowledgeStatus(status)
	resp.OK = true
	OK(w, resp)
}

// WatchKnowledgeLocalService 把子进程挂到应用生命周期上。
//
// 挂点选 lifecycleCtx（与 9 个 api.Start* 后台任务同一个父 ctx）：
// 桌面版的 app.Run() 退出时会 cancel 它，独立网关则是 SIGINT/SIGTERM。
// 不挂的话，应用退出后 pageindex-service 会变成一个占着随机端口的孤儿进程。
func (h *AdminHandler) WatchKnowledgeLocalService(ctx context.Context) {
	if ctx == nil {
		return
	}
	go func() {
		<-ctx.Done()
		if svc := h.localKnowledgeIfAny(); svc != nil {
			svc.Shutdown()
			slog.Info("local knowledge service stopped with application lifecycle")
		}
	}()
}

// localKnowledgeService 返回（必要时创建）单例管理器。
//
// 单例是必须的：每次请求都 new 一个就没人知道上一个子进程的 pid，收尸也就失效了。
func (h *AdminHandler) localKnowledgeService() *knowledge.LocalService {
	if h.localKnowledge != nil {
		return h.localKnowledge
	}
	h.localKnowledgeOnce.Do(func() {
		h.localKnowledge = knowledge.NewLocalService(h.localKnowledgeOptions())
	})
	return h.localKnowledge
}

// localKnowledgeIfAny 只读已创建的管理器（生命周期收尸用，不触发创建）。
func (h *AdminHandler) localKnowledgeIfAny() *knowledge.LocalService {
	return h.localKnowledge
}

// localKnowledgeOptions 从当前进程的配置/环境推导探测参数。
func (h *AdminHandler) localKnowledgeOptions() knowledge.LocalServiceOptions {
	return knowledge.LocalServiceOptions{
		DataDir:    firstNonEmpty(os.Getenv("CHIRON_DESKTOP_LOCAL_DATA_DIR"), adminLocalKnowledgeDataDir()),
		RepoRoot:   strings.TrimSpace(os.Getenv(knowledge.LocalServiceRepoRootEnv)),
		ServiceDir: strings.TrimSpace(os.Getenv(knowledge.LocalServiceDirEnv)),
		PythonPath: strings.TrimSpace(os.Getenv(knowledge.LocalServicePythonEnv)),
		Env:        h.localKnowledgeEnv(),
	}
}

// localKnowledgeEnv 组装子进程需要的运行时环境。
//
// 桌面版启动时已把 POSTGRES_DSN / REDIS_URL 等写回进程环境（见
// cmd/chiron-desktop/main.go 的 gatewayEnv），子进程会继承；这里只补
// 独立部署（chiron 网关单跑）时从 cfg 能推出来、但环境里没有的那几个。
func (h *AdminHandler) localKnowledgeEnv() map[string]string {
	env := map[string]string{}
	if h.cfg != nil {
		if token := strings.TrimSpace(h.cfg.InternalToken); token != "" {
			env["INTERNAL_TOKEN"] = token
		}
		if secret := strings.TrimSpace(h.cfg.AppSecret); secret != "" {
			env["APP_SECRET"] = secret
		}
		if dsn := strings.TrimSpace(h.cfg.PostgresDSN); dsn != "" {
			env["POSTGRES_DSN"] = dsn
		}
		if strings.TrimSpace(os.Getenv("REDIS_URL")) == "" {
			if redisURL := adminRedisURL(h.cfg.RedisAddr, h.cfg.RedisPassword, h.cfg.RedisDB); redisURL != "" {
				env["REDIS_URL"] = redisURL
			}
		}
	}
	return env
}

// adminRedisURL 拼 REDIS_URL（与 stack.BuildGatewayEnv 的写法一致）。
func adminRedisURL(addr, password string, dbIndex int) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	raw := "redis://" + addr
	if pwd := strings.TrimSpace(password); pwd != "" {
		raw = "redis://" + url.UserPassword("", pwd).String() + "@" + addr
	}
	if dbIndex > 0 {
		raw += "/" + strconv.Itoa(dbIndex)
	}
	return raw
}

// adminLocalKnowledgeDataDir 是本地数据目录（与 stack.LocalDataDir 同一约定）。
//
// 这里不 import internal/shell/stack：那个包带 Wails 依赖，网关不该被它拖进来。
func adminLocalKnowledgeDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "Chiron", "local")
}
