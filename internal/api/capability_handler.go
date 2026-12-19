package api

import (
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/shell/capabilities"
)

// capabilityService 是本进程的能力安装器。
//
// 走包级引用而不是塞进 SystemHandler：能力安装器由桌面壳在启动时创建
// （需要数据目录），而路由表在更早构造；与 db.GlobalDBManager 的用法一致。
var capabilityService *capabilities.Service

// SetCapabilityService 由桌面壳在启动时注入能力安装器。
func SetCapabilityService(service *capabilities.Service) {
	capabilityService = service
}

// CapabilityHandler 暴露能力清单与安装/导入接口。
type CapabilityHandler struct{}

func NewCapabilityHandler() *CapabilityHandler { return &CapabilityHandler{} }

// RegisterRoutes 把能力接口挂到网关。
//
// 读接口只要登录态，写接口要求管理员权限：安装/导入会往磁盘落可执行内容，
// 不该让任意登录用户触发。
func (h *CapabilityHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/system/capabilities",
		authMW(rlMW(http.HandlerFunc(h.List))))
	mux.Handle("GET /v1/system/capabilities/{name}/progress",
		authMW(rlMW(http.HandlerFunc(h.Progress))))
	mux.Handle("POST /v1/system/capabilities/{name}/install",
		authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.Install)))))
	mux.Handle("POST /v1/system/capabilities/{name}/import",
		authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.Import)))))
	mux.Handle("POST /v1/system/capabilities/{name}/cancel",
		authMW(rlMW(RequirePermission(auth.PermAdminWrite)(http.HandlerFunc(h.Cancel)))))
}

// serviceOrExplain 拿到安装器；缺失时给出可读原因而不是 500。
func (h *CapabilityHandler) serviceOrExplain(w http.ResponseWriter) (*capabilities.Service, bool) {
	if capabilityService == nil {
		ServiceUnavailable(w, "能力安装器未初始化（桌面壳未注入）")
		return nil, false
	}
	return capabilityService, true
}

func capabilityName(r *http.Request) string {
	return strings.TrimSpace(r.PathValue("name"))
}

func (h *CapabilityHandler) List(w http.ResponseWriter, r *http.Request) {
	service, ok := h.serviceOrExplain(w)
	if !ok {
		return
	}
	OK(w, service.List())
}

func (h *CapabilityHandler) Progress(w http.ResponseWriter, r *http.Request) {
	service, ok := h.serviceOrExplain(w)
	if !ok {
		return
	}
	name := capabilityName(r)
	if name == "" {
		BadRequest(w, "能力名为空")
		return
	}
	OK(w, map[string]any{"ok": true, "progress": service.Progress(name)})
}

func (h *CapabilityHandler) Install(w http.ResponseWriter, r *http.Request) {
	service, ok := h.serviceOrExplain(w)
	if !ok {
		return
	}
	name := capabilityName(r)
	if name == "" {
		BadRequest(w, "能力名为空")
		return
	}
	OK(w, service.Install(name))
}

func (h *CapabilityHandler) Import(w http.ResponseWriter, r *http.Request) {
	service, ok := h.serviceOrExplain(w)
	if !ok {
		return
	}
	name := capabilityName(r)
	if name == "" {
		BadRequest(w, "能力名为空")
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, err.Error())
		return
	}
	OK(w, service.ImportOffline(name, body.Path))
}

func (h *CapabilityHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	service, ok := h.serviceOrExplain(w)
	if !ok {
		return
	}
	name := capabilityName(r)
	if name == "" {
		BadRequest(w, "能力名为空")
		return
	}
	OK(w, service.Cancel(name))
}
