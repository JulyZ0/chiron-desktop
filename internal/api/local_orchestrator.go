package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

// 进程内 LLM 编排器的装配与刷新。
//
// 为什么需要这一层：桌面版的 provider/key 全部由后台"服务商管理"写进
// `llm_provider_keys`，环境变量里一个都没有。而 `llm.BuildFromEnv` 只认环境变量，
// 于是编排器永远是"无 provider"状态——本地代理循环建不起来，对话只能退回
// 已经删除的 Python 引擎，用户看到的就是"一直思考中"/"Service temporarily
// unavailable"。这里把管理端的密钥（解密后）与 base_url 覆盖喂给编排器。
//
// 另一个关键是**不能只构建一次**（历史实现用 sync.Once）：管理员加/换/禁用 key、
// 改端点之后，下一轮必须用新的凭据。所以按"构造输入的指纹"缓存，指纹变了就重建。

// localOrchestratorInput 是一次装配的全部输入，也是缓存的指纹来源。
type localOrchestratorInput struct {
	seeds     map[string][]string
	overrides map[string]string
	allowlist map[string][]string
	// fingerprint 覆盖所有会影响构造结果的事实：provider、每把 key 的散列与权重、
	// 端点覆盖、模型名单。key 内容本身不进指纹（不进日志/内存快照），只进散列。
	fingerprint string
}

// localOrchestratorCache 缓存"当前配置下的编排器"。
type localOrchestratorCache struct {
	mu  sync.Mutex
	sig string
	// built 是上一次成功构造的结果；失败不缓存（下次重试）。
	built *gateway.Orchestrator
	err   error
	// builtAt 仅用于日志与排查。
	builtAt time.Time
}

var localOrchCache localOrchestratorCache

// resetLocalOrchestratorCache 清空缓存（测试用）。
func resetLocalOrchestratorCache() {
	localOrchCache.mu.Lock()
	localOrchCache.sig = ""
	localOrchCache.built = nil
	localOrchCache.err = nil
	localOrchCache.builtAt = time.Time{}
	localOrchCache.mu.Unlock()
}

// loadLocalOrchestratorInput 从库（权威）读出装配输入。
//
// 只读 DB 不读 Redis keyset 的理由：Redis 里的 keyset 是给已删除的引擎路径用的
// 运行时镜像，存的是密文；这里要的是"当前配了什么"这个事实，库才是权威。
func loadLocalOrchestratorInput(ctx context.Context, appSecret string) (localOrchestratorInput, error) {
	input := localOrchestratorInput{
		seeds:     map[string][]string{},
		overrides: map[string]string{},
	}
	if db.Pool == nil {
		return input, errors.New("database unavailable")
	}

	var store *settings.Store
	rows, err := db.Pool.Query(ctx,
		`SELECT provider, encrypted_key, key_hash, COALESCE(weight, 0)
		   FROM llm_provider_keys
		  WHERE status = 'active'
		  ORDER BY provider, COALESCE(weight, 0) DESC, created_at, key_hash`)
	if err != nil {
		return input, fmt.Errorf("list provider keys: %w", err)
	}
	defer rows.Close()

	sig := sha256.New()
	for rows.Next() {
		var provider, encrypted, keyHash string
		var weight int
		if rows.Scan(&provider, &encrypted, &keyHash, &weight) != nil {
			continue
		}
		provider = strings.ToLower(strings.TrimSpace(provider))
		if provider == "" {
			continue
		}
		// 权重 0 是"不参与选择"（管理员用来把流量从某把 key 上摘掉）。
		if weight == 0 {
			_, _ = fmt.Fprintf(sig, "%s|%s|w0;", provider, keyHash)
			continue
		}
		if store == nil {
			store = settings.New(db.Pool, appSecret)
		}
		plain, decryptErr := decryptProviderKey(store, encrypted)
		if decryptErr != nil {
			// 一把解不开的 key 不该让整个 provider 消失：记日志、跳过这把。
			slog.Warn("local orchestrator: provider key decrypt failed",
				"provider", provider, "error", decryptErr)
			_, _ = fmt.Fprintf(sig, "%s|%s|bad;", provider, keyHash)
			continue
		}
		input.seeds[provider] = append(input.seeds[provider], plain)
		_, _ = fmt.Fprintf(sig, "%s|%s;", provider, keyHash)
	}
	if err := rows.Err(); err != nil {
		return input, fmt.Errorf("read provider keys: %w", err)
	}

	input.overrides = llmProviderBaseURLOverrides(ctx)
	baseURLs := make([]string, 0, len(input.overrides))
	for name, base := range input.overrides {
		baseURLs = append(baseURLs, name+"="+base)
	}
	sort.Strings(baseURLs)
	_, _ = fmt.Fprintf(sig, "overrides|%s", strings.Join(baseURLs, ";"))

	input.allowlist = enabledModelsByProvider(ctx)
	allowParts := make([]string, 0, len(input.allowlist))
	for provider, models := range input.allowlist {
		allowParts = append(allowParts, provider+"="+strings.Join(models, ","))
	}
	sort.Strings(allowParts)
	_, _ = fmt.Fprintf(sig, "models|%s", strings.Join(allowParts, ";"))

	input.fingerprint = hex.EncodeToString(sig.Sum(nil))
	return input, nil
}

// enabledModelsByProvider 读"已启用模型"的 provider → 模型名映射。
//
// 这份名单会当作该 provider 的模型白名单：内置的套餐前缀表是 Python 时代的
// 静态表，会把上游真实提供、且用户已在模型配置里启用的模型挡掉（例如
// opencode-go 计划下的 claude / gemini 型号）。读不到就返回空表——空表意味着
// "不改写内置规则"，而不是"一个模型都不许"。
func enabledModelsByProvider(ctx context.Context) map[string][]string {
	out := map[string][]string{}
	if db.ReadPool() == nil {
		return out
	}
	rows, err := db.ReadPool().Query(ctx,
		`SELECT provider, name FROM llm_models WHERE enabled = true ORDER BY provider, name`)
	if err != nil {
		slog.Warn("local orchestrator: list enabled models failed", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var provider, name string
		if rows.Scan(&provider, &name) != nil {
			continue
		}
		provider = strings.ToLower(strings.TrimSpace(provider))
		name = strings.TrimSpace(name)
		if provider == "" || name == "" {
			continue
		}
		out[provider] = append(out[provider], name)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("local orchestrator: read enabled models failed", "error", err)
	}
	return out
}

// localOrchestrator 返回"当前配置下"的编排器。
//
// 没有可用 provider 时返回错误——调用方据此给用户可执行的提示，而不是拿空编排器
// 去调、等到运行期再报一个看不出原因的错。
func localOrchestrator(ctx context.Context, appSecret string) (*gateway.Orchestrator, error) {
	input, err := loadLocalOrchestratorInput(ctx, appSecret)
	if err != nil {
		return nil, err
	}

	// 缓存对象先建出来：即使一个 provider 都没配（编排器构造失败），后台
	// 「缓存」面板也要能显示"缓存层在、按什么参数在跑、当前 0 流量"，
	// 而不是"数据不可用"。
	_ = sharedSemanticCache(appSecret)

	localOrchCache.mu.Lock()
	defer localOrchCache.mu.Unlock()

	if localOrchCache.sig == input.fingerprint {
		if localOrchCache.built != nil {
			return localOrchCache.built, nil
		}
		// 同一份输入上一次就失败了：把那次的原因原样返回，别每轮都重算。
		if localOrchCache.err != nil {
			return nil, localOrchCache.err
		}
	}

	built, buildErr := llm.BuildFromEnv(llm.EnvBuildOptions{
		AppSecret:        appSecret,
		KeysetSeeds:      input.seeds,
		KeysetOverrides:  input.overrides,
		KeysetAllowlists: input.allowlist,
	})
	if buildErr != nil {
		localOrchCache.sig = input.fingerprint
		localOrchCache.built = nil
		localOrchCache.err = buildErr
		return nil, buildErr
	}
	orchestrator := attachSemanticCache(built.Orchestrator, appSecret)
	localOrchCache.sig = input.fingerprint
	localOrchCache.built = orchestrator
	localOrchCache.err = nil
	localOrchCache.builtAt = time.Now()
	slog.Info("local orchestrator ready",
		"providers", built.Providers, "skipped", built.Skipped,
		"cache", "go-semantic",
		"detail", llm.DescribeBuild(built))
	return orchestrator, nil
}

// firstEnabledModelName 取一个"能用来生成标题/压缩"的默认模型名。
//
// 为什么不是环境变量：桌面版没有 env 里的默认模型。后台配了什么模型，就用
// 第一个启用的（按 provider、name 排序，稳定可复现）。一个都没有时返回空串，
// 调用方据此关闭标题/压缩，而不是发一个空模型的请求把错误写进会话。
func firstEnabledModelName(ctx context.Context) string {
	if db.ReadPool() == nil {
		return ""
	}
	var name string
	err := db.ReadPool().QueryRow(ctx,
		`SELECT name FROM llm_models WHERE enabled = true ORDER BY provider, name LIMIT 1`).Scan(&name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}
