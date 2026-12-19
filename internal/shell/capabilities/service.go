package capabilities

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
)

// Service 是对外（Wails 绑定 / 设置页 / 引导页）暴露的能力门面。
//
// 安装是**异步**的：chromium 这类负载上百兆，同步跑会把 ui 线程卡住。
// 调用 Install 立刻返回，进度用 Progress 轮询——比事件通道简单，也不会因为
// 前端错过一帧就永远停在 0%。
type Service struct {
	mu        sync.Mutex
	installer *Installer
	manifest  *Manifest
	loadErr   error
	jobs      map[string]Progress
	cancel    map[string]context.CancelFunc
}

// NewService 以 root 为安装根目录创建服务（root 通常是 <数据目录>/capabilities）。
//
// bundleRoot 是随包资源目录（安装目录下的 resources）：内置件（ripgrep /
// cua-driver）在那里，不在 root 下。留空表示"不探测内置件"。
func NewService(root, bundleRoot string) *Service {
	service := &Service{
		installer: NewInstaller(root),
		jobs:      make(map[string]Progress),
		cancel:    make(map[string]context.CancelFunc),
	}
	service.installer.SetBundleRoot(bundleRoot)
	manifest, err := LoadManifest()
	if err != nil {
		service.loadErr = err
		return service
	}
	service.manifest = manifest
	return service
}

// Root 返回安装根目录。
func (s *Service) Root() string { return s.installer.Root }

// List 返回全部能力的状态；清单加载失败时返回清单错误，让 UI 能说清原因。
func (s *Service) List() map[string]any {
	s.mu.Lock()
	manifest := s.manifest
	loadErr := s.loadErr
	s.mu.Unlock()

	if loadErr != nil {
		return map[string]any{"ok": false, "reason": "manifest-invalid", "message": loadErr.Error()}
	}
	states := make([]State, 0, len(manifest.Capabilities))
	for _, capability := range manifest.Capabilities {
		states = append(states, s.installer.State(manifest, capability.Name))
	}
	return map[string]any{"ok": true, "root": s.installer.Root, "capabilities": states}
}

// Progress 返回某能力的安装进度；从未安装过时返回空阶段。
func (s *Service) Progress(name string) Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobs[name]
}

// Install 启动后台安装并立即返回。
//
// 已在安装中则直接返回当前进度，不重复下载。
func (s *Service) Install(name string) map[string]any {
	s.mu.Lock()
	if s.manifest == nil {
		message := "能力清单不可用"
		if s.loadErr != nil {
			message = s.loadErr.Error()
		}
		s.mu.Unlock()
		return map[string]any{"ok": false, "reason": "manifest-invalid", "message": message}
	}
	if _, running := s.cancel[name]; running {
		progress := s.jobs[name]
		s.mu.Unlock()
		return map[string]any{"ok": true, "alreadyRunning": true, "progress": progress}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel[name] = cancel
	s.jobs[name] = Progress{Name: name, Phase: PhaseResolve}
	manifest := s.manifest
	s.mu.Unlock()

	go func() {
		_, err := s.installer.Install(ctx, manifest, name, func(progress Progress) {
			s.mu.Lock()
			s.jobs[name] = progress
			s.mu.Unlock()
		})
		s.mu.Lock()
		if err != nil {
			s.jobs[name] = Progress{Name: name, Phase: PhaseFailed, Error: err.Error()}
		} else {
			s.jobs[name] = Progress{Name: name, Phase: PhaseDone}
		}
		delete(s.cancel, name)
		s.mu.Unlock()
		cancel()
	}()
	return map[string]any{"ok": true, "started": true}
}

// Cancel 取消正在进行的安装。
func (s *Service) Cancel(name string) map[string]any {
	s.mu.Lock()
	cancel, running := s.cancel[name]
	s.mu.Unlock()
	if !running {
		return map[string]any{"ok": false, "reason": "not-running"}
	}
	cancel()
	return map[string]any{"ok": true}
}

// ImportOffline 从本地压缩包/文件安装，供无外网环境使用。
//
// 走的是同一条校验+落盘路径：离线包不会被特殊对待，摘要照样校验。
func (s *Service) ImportOffline(name, path string) map[string]any {
	s.mu.Lock()
	manifest := s.manifest
	loadErr := s.loadErr
	s.mu.Unlock()

	if loadErr != nil {
		return map[string]any{"ok": false, "reason": "manifest-invalid", "message": loadErr.Error()}
	}
	capability, ok := manifest.Find(name)
	if !ok {
		return map[string]any{"ok": false, "reason": "unknown-capability", "message": name}
	}
	if capability.Bundled {
		return map[string]any{
			"ok": false, "reason": "bundled",
			"message": fmt.Errorf("capabilities: %s 随安装包内置，无需导入", name).Error(),
		}
	}
	offline := capability
	offline.URLs = []string{"file://" + filepath.Clean(path)}
	if _, err := s.installer.Install(context.Background(), &Manifest{Capabilities: []Capability{offline}},
		name, nil); err != nil {
		return map[string]any{"ok": false, "reason": "install-failed", "message": err.Error()}
	}
	return map[string]any{"ok": true, "installed": true}
}
