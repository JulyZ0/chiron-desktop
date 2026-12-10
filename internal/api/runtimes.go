package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/runtime"
)

// 运行时管理端点（P8-2b 的管理面，见 docs/plans.md §5.10）。
//
// 与 admin handler 一样的风格：`RegisterRoutes` 挂到 mux，路径里用 `{kind}`/`{version}`。
// 前缀由调用方决定（admin 区用空前缀，公开 v1 用 `/v1`），这样同一份 handler
// 能同时服务"管理员面"与"用户自装"两种场景。
//
// 端点：
//
//	GET    /runtimes                     已装 + 可用
//	POST   /runtimes/{kind}/{version}/install
//	DELETE /runtimes/{kind}/{version}[?force=1]
//	POST   /runtimes/{kind}/{version}/verify
//	POST   /runtimes/import              离线 zip 导入
//	GET    /runtimes/disk                占用与水位

// RuntimeHandler 是运行时管理面。
type RuntimeHandler struct {
	manager *runtime.Manager
	// Manifest 提供"可用但未装"的清单；为空时只报已装。
	Manifest runtime.Manifest
	// Policy 决定哪些版本被禁用（可为零值 + HasPolicy=false）。
	Policy    runtime.Policy
	HasPolicy bool
	// ImportRunner 执行离线导入（nil 时 import 端点返回 501）。
	ImportRunner func(kind runtime.Kind, version, archivePath string) error
	// FreeBytes 查询剩余空间（nil 时 disk 端点不含水位）。
	FreeBytes func(path string) (int64, error)
	// MinFreeBytes 是水位阈值。
	MinFreeBytes int64
}

// RegisterRuntimeRoutes 挂载端点。
func (h *RuntimeHandler) RegisterRuntimeRoutes(mux *http.ServeMux, prefix string) {
	if h == nil || h.manager == nil {
		return
	}
	base := strings.TrimSuffix(prefix, "/")
	mux.HandleFunc("GET "+base+"/runtimes", h.List)
	mux.HandleFunc("GET "+base+"/runtimes/disk", h.Disk)
	mux.HandleFunc("POST "+base+"/runtimes/import", h.Import)
	mux.HandleFunc("POST "+base+"/runtimes/{kind}/{version}/install", h.Install)
	mux.HandleFunc("POST "+base+"/runtimes/{kind}/{version}/verify", h.Verify)
	mux.HandleFunc("DELETE "+base+"/runtimes/{kind}/{version}", h.Uninstall)
}

// runtimeListEntry 是列表里的一项。
type runtimeListEntry struct {
	Kind        string `json:"kind"`
	Version     string `json:"version"`
	Platform    string `json:"platform,omitempty"`
	Installed   bool   `json:"installed"`
	State       string `json:"state,omitempty"`
	Reason      string `json:"reason,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	Refs        int    `json:"refs,omitempty"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	Blocked     bool   `json:"blocked,omitempty"`
	BlockReason string `json:"block_reason,omitempty"`
}

// List 返回已装与可用。
//
// 已装来自索引（便携副本）；可用来自清单。**被策略禁用的标出来**，
// 否则用户会看到"可用"然后点安装再失败。
func (h *RuntimeHandler) List(w http.ResponseWriter, r *http.Request) {
	layout := h.manager.Layout()
	index, err := runtime.ReadIndex(layout)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "读取索引失败："+err.Error())
		return
	}
	state, _ := runtime.ReadState(layout)
	usage, _ := h.manager.DiskUsage()
	usageByKey := map[string]runtime.Usage{}
	for _, item := range usage {
		usageByKey[string(item.Kind)+"|"+item.Version] = item
	}

	seen := map[string]bool{}
	entries := make([]runtimeListEntry, 0, len(index.Entries))
	for _, record := range index.Entries {
		key := string(record.Kind) + "|" + record.Version
		seen[key] = true
		entry := runtimeListEntry{
			Kind: string(record.Kind), Version: record.Version, Platform: record.Platform,
			Installed: true, LastUsedAt: record.LastUsedAt,
			SizeBytes: usageByKey[key].Bytes, Refs: usageByKey[key].Refs,
		}
		if item, ok := state.Get(record.Kind, record.Version, record.Platform); ok {
			entry.State = string(item.State)
			entry.Reason = item.Reason
		}
		if h.HasPolicy {
			if blocked, reason := h.Policy.Blocked(record.Kind, record.Version); blocked {
				entry.Blocked = true
				entry.BlockReason = reason
			}
		}
		entries = append(entries, entry)
	}
	for _, spec := range h.Manifest.Runtimes {
		// 组件不在"运行时列表"里出现（它们属于某个运行时的子项）
		if spec.Name != "" {
			continue
		}
		key := string(spec.Kind) + "|" + spec.Version
		if seen[key] {
			continue
		}
		entry := runtimeListEntry{
			Kind: string(spec.Kind), Version: spec.Version, Platform: spec.Platform,
		}
		if h.HasPolicy {
			if blocked, reason := h.Policy.Blocked(spec.Kind, spec.Version); blocked {
				entry.Blocked = true
				entry.BlockReason = reason
			}
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(a, b int) bool {
		if entries[a].Kind != entries[b].Kind {
			return entries[a].Kind < entries[b].Kind
		}
		return runtime.CompareVersions(entries[a].Version, entries[b].Version) < 0
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"count":   len(entries),
		"entries": entries,
	})
}

// Install 安装指定版本。
func (h *RuntimeHandler) Install(w http.ResponseWriter, r *http.Request) {
	kind, version, ok := h.params(w, r)
	if !ok {
		return
	}
	if h.HasPolicy {
		if blocked, reason := h.Policy.Blocked(kind, version); blocked {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": "runtime blocked by policy", "reason": reason,
			})
			return
		}
	}
	spec, found := h.Manifest.Lookup(kind, version, "")
	if !found {
		writeJSONError(w, http.StatusNotFound, "清单里没有该运行时："+string(kind)+" "+version)
		return
	}
	outcome, err := h.manager.Ensure(r.Context(), spec)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "安装失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": string(kind), "version": version,
		"entry": outcome.EntryPath, "reused": outcome.Reused,
		"state": string(outcome.State),
	})
}

// Uninstall 卸载。有引用时要 `?force=1` 才删。
func (h *RuntimeHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	kind, version, ok := h.params(w, r)
	if !ok {
		return
	}
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	if err := h.manager.Uninstall(kind, version, "", force); err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, runtime.ErrRuntimeReferenced):
			status = http.StatusConflict
		case errors.Is(err, runtime.ErrRuntimeInUse):
			status = http.StatusLocked
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": string(kind), "version": version, "deleted": true, "forced": force,
	})
}

// Verify 自检；`?repair=1` 时尝试修复。
func (h *RuntimeHandler) Verify(w http.ResponseWriter, r *http.Request) {
	kind, version, ok := h.params(w, r)
	if !ok {
		return
	}
	repair := r.URL.Query().Get("repair") == "1"
	opt := runtime.VerifyOptions{Repair: repair}
	if repair {
		if spec, found := h.Manifest.Lookup(kind, version, ""); found {
			opt.Spec = &spec
		} else {
			writeJSONError(w, http.StatusBadRequest, "清单里没有该运行时，无法修复")
			return
		}
	}
	result, err := h.manager.Verify(r.Context(), kind, version, "", opt)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "校验失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": string(kind), "version": version,
		"state": string(result.State), "reason": result.Reason, "repaired": result.Repaired,
	})
}

// Import 离线导入（需要调用方提供 ImportRunner）。
func (h *RuntimeHandler) Import(w http.ResponseWriter, r *http.Request) {
	if h.ImportRunner == nil {
		writeJSONError(w, http.StatusNotImplemented, "当前离线导入未启用")
		return
	}
	var body struct {
		Kind        string `json:"kind"`
		Version     string `json:"version"`
		ArchivePath string `json:"archive_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求体不是合法 JSON："+err.Error())
		return
	}
	kind, err := runtime.ParseKind(body.Kind)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Version) == "" || strings.TrimSpace(body.ArchivePath) == "" {
		writeJSONError(w, http.StatusBadRequest, "version 与 archive_path 都是必需的")
		return
	}
	if err := h.ImportRunner(kind, body.Version, body.ArchivePath); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "导入失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": string(kind), "version": body.Version, "imported": true,
	})
}

// Disk 返回占用与水位。
func (h *RuntimeHandler) Disk(w http.ResponseWriter, r *http.Request) {
	usage, err := h.manager.DiskUsage()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "统计失败："+err.Error())
		return
	}
	payload := map[string]any{"entries": usage}
	var total int64
	for _, item := range usage {
		total += item.Bytes
	}
	payload["total_bytes"] = total
	if h.FreeBytes != nil {
		if free, freeErr := h.FreeBytes(h.manager.Layout().Prefix); freeErr == nil {
			payload["free_bytes"] = free
			payload["min_free_bytes"] = h.MinFreeBytes
			payload["under_pressure"] = free < h.MinFreeBytes
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

// params 解析路径里的 kind + version。
func (h *RuntimeHandler) params(w http.ResponseWriter, r *http.Request) (runtime.Kind, string, bool) {
	kind, err := runtime.ParseKind(r.PathValue("kind"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return "", "", false
	}
	version := strings.TrimSpace(r.PathValue("version"))
	if version == "" {
		writeJSONError(w, http.StatusBadRequest, "version 为空")
		return "", "", false
	}
	return kind, version, true
}

// writeJSONError 写错误响应。
//
// 复用包内已有的 `writeJSON`（internal_storage_handler.go）：
// 同一包内两个同名 helper 会编译失败，也不该有两套响应头写法。
func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}
