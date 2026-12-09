package knowledge

import (
	"fmt"
	"strings"
)

// ProviderFactory 构造一个 provider 实例。
//
// 用工厂函数而不是直接 new：真实的 RemoteProvider 需要 HTTP 栈，
// 而注册表的逻辑（挑选、降级、健康检查兜底）与 HTTP 无关。
// 工厂注入让这套逻辑能脱离网络测试。
type ProviderFactory func(name, apiKey, folderID, userFolderID string) (KnowledgeProvider, error)

// SettingsLoader 从存储加载用户设置。
//
// 返回 nil 表示该用户没有配置记录（不是错误）。
type SettingsLoader func(userID string) (*UserKnowledgeSettings, error)

// Registry 是知识库 provider 的注册表。对应 providers/registry.py。
type Registry struct {
	factory    ProviderFactory
	loader     SettingsLoader
	builtinURL string
}

// NewRegistry 返回注册表。
//
// builtinURL 决定默认 provider：有内置服务时默认 selfhosted。
func NewRegistry(factory ProviderFactory, loader SettingsLoader, builtinURL string) *Registry {
	return &Registry{
		factory:    factory,
		loader:     loader,
		builtinURL: builtinURL,
	}
}

// BuildProvider 按名字构造 provider。
//
// 对应 build_provider。名字不认识直接报错——
// 这里报错比构造出一个跑不通的实例好，后者要到调用时才发现。
func (r *Registry) BuildProvider(name, apiKey, folderID, userFolderID string) (KnowledgeProvider, error) {
	if !IsKnownProvider(name) {
		return nil, fmt.Errorf("%w: 未知的知识库 provider %q", ErrKnowledge, name)
	}
	if r.factory == nil {
		return nil, WrapProviderUnavailable("provider 工厂未配置")
	}
	return r.factory(name, apiKey, folderID, userFolderID)
}

// ResolveForUser 为一个用户解析出可用的 provider。
//
// 对应 resolve_for_user。返回 (provider, settings, health) 三件套：
// 即使 provider 为 nil 也要返回 settings 与 health——调用方需要
// 用它们判断「是没配置还是配置有问题」。
//
// **两类失败都按「不可用」上报而不是抛错**：
//   - 构造失败（配置有问题）
//   - 健康检查抛异常（约定上不该发生，但要兜底）
//
// 抛错会变成 500，而这两种情况都是可预期的配置问题，应该给出可读的提示。
func (r *Registry) ResolveForUser(userID, folderID string) (KnowledgeProvider, *UserKnowledgeSettings, HealthResult) {
	if strings.TrimSpace(userID) == "" {
		return nil, nil, HealthResult{OK: false, Status: StatusDisabled, Detail: "缺少用户身份"}
	}

	var settings *UserKnowledgeSettings
	if r.loader != nil {
		loaded, err := r.loader(userID)
		if err != nil {
			return nil, nil, HealthResult{
				OK: false, Status: StatusError,
				Detail: fmt.Sprintf("加载知识库设置失败: %v", err),
			}
		}
		settings = loaded
	}

	providerName := EffectiveProviderName(settings, r.builtinURL)
	if providerName == "" {
		// 两种原因给不同的文案：用户能据此判断是要去选 provider
		// 还是要去配环境变量
		detail := "尚未选择知识库 provider，且未检测到内置检索服务（KNOWLEDGE_SERVICE_URL 未配置）"
		if settings != nil {
			detail = "知识库 provider 为空，且未检测到内置检索服务（KNOWLEDGE_SERVICE_URL 未配置）"
		}
		return nil, settings, HealthResult{OK: false, Status: StatusDisabled, Detail: detail}
	}

	if settings == nil {
		settings = &UserKnowledgeSettings{
			UserID:   userID,
			TenantID: 0,
			Provider: providerName,
		}
	}

	provider, err := r.BuildProvider(providerName, settings.CloudAPIKey, folderID, settings.CloudFolderID)
	if err != nil {
		return nil, settings, HealthResult{OK: false, Status: StatusError, Detail: err.Error()}
	}

	// health 的约定是不抛错，但构造出来的实现可能违反约定。
	// 兜底而不是让 panic 冒到 HTTP 层。
	var health HealthResult
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				health = HealthResult{
					OK: false, Status: StatusError,
					Detail: fmt.Sprintf("健康检查异常: %v", recovered),
				}
			}
		}()
		health = provider.Health()
	}()

	return provider, settings, health
}

// SelfhostedHealth 检查内置 provider 的健康状态。
//
// 对应 selfhosted_health。不依赖用户设置——这是「这个部署能不能用
// 知识库」的全局判断，与具体用户无关。
func (r *Registry) SelfhostedHealth() HealthResult {
	provider, err := r.BuildProvider(ProviderSelfhosted, "", "", "")
	if err != nil {
		return HealthResult{OK: false, Status: StatusError, Detail: err.Error()}
	}

	var health HealthResult
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				health = HealthResult{
					OK: false, Status: StatusError,
					Detail: fmt.Sprintf("健康检查异常: %v", recovered),
				}
			}
		}()
		health = provider.Health()
	}()
	return health
}
