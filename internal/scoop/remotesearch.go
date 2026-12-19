package scoop

import (
	"context"
	"encoding/json"
	"fmt"
	endpoints "github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// maxRemoteIndexBytes 是单个远端索引响应的读取上限。
const maxRemoteIndexBytes = 8 << 20

// RemoteIndexConfig 控制远端索引搜索。零值即可用（GitHub 公共 API）。
type RemoteIndexConfig struct {
	// BaseURL 默认 https://api.github.com；测试可指向 httptest 服务。
	BaseURL string
	// TTL 是索引缓存时长，默认 10 分钟。
	//
	// GitHub 未认证 API 是 60 次/小时：4 个默认 bucket × 2 次请求 ÷ 10 分钟
	// = 48 次/小时，留了余量。调小 TTL 会直接撞限流。
	TTL time.Duration
	// Client 默认 10s 超时。
	Client *http.Client
	// MaxItems 是单次返回上限，默认 50。
	MaxItems int
}

func (c RemoteIndexConfig) withDefaults() RemoteIndexConfig {
	if strings.TrimSpace(c.BaseURL) == "" {
		c.BaseURL = endpoints.GitHubAPI
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.TTL <= 0 {
		c.TTL = 10 * time.Minute
	}
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 10 * time.Second}
	}
	if c.MaxItems <= 0 {
		c.MaxItems = 50
	}
	return c
}

// remoteIndex 是一个 bucket 的远端索引缓存。
type remoteIndex struct {
	names     []string
	fetchedAt time.Time
	// err 是上次抓取的可读原因（网络/限流/非 GitHub），用于解释空结果。
	err string
}

// remoteCache 按 bucket 名缓存远端索引。
type remoteCache struct {
	mu      sync.Mutex
	entries map[string]remoteIndex
}

// githubOwnerRepo 校验 owner/repo 段。
//
// 必须以字母数字/_/- 开头：允许 "." 开头会让 ".."（路径遍历）通过校验。
var githubOwnerRepo = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

// parseGitHubRepo 从 bucket URL 里取出 owner/repo。
//
// 只接受 github.com：远端索引搜索只查白名单 bucket 的公开仓库，
// 不接受调用方指定的任意地址（否则就是一个出站请求的开放代理）。
func parseGitHubRepo(raw string) (owner, repo string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", false
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return "", "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return "", "", false
	}
	segments := strings.Split(strings.Trim(strings.TrimSuffix(parsed.Path, ".git"), "/"), "/")
	if len(segments) < 2 {
		return "", "", false
	}
	owner, repo = segments[0], segments[1]
	if !githubOwnerRepo.MatchString(owner) || !githubOwnerRepo.MatchString(repo) {
		return "", "", false
	}
	return owner, repo, true
}

// RemoteSearch 在**远端索引**里搜应用。
//
// 与本地搜索的区别：本地搜索只覆盖已克隆的 bucket；这里直接查白名单 bucket
// 在 GitHub 上的 manifest 清单，因此未克隆也能搜到。同一 TTL 内命中缓存。
//
// 结果不代表可安装：bucket 未克隆时 install 仍会失败并给出原因，
// 所以远端命中一律带 status=remote，UI 不要当成本地可用。
func (s *Service) RemoteSearch(ctx context.Context, query string) ([]AppSummary, []string, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, []string{"搜索词为空：输入应用名的一部分（例如 git、node、python）"}, nil
	}
	cfg := s.RemoteIndex.withDefaults()
	var notes []string

	var out []AppSummary
	seen := map[string]bool{}
	for _, bucket := range s.Config.Buckets {
		owner, repo, ok := parseGitHubRepo(bucket.URL)
		if !ok {
			notes = append(notes, "bucket "+bucket.Name+" 不是 github.com 仓库，远端索引搜索跳过")
			continue
		}
		names, reason := s.remoteNames(ctx, cfg, bucket.Name, owner, repo)
		if reason != "" {
			notes = append(notes, "bucket "+bucket.Name+"：远端索引不可用（"+reason+"）")
			continue
		}
		for _, name := range names {
			if !strings.Contains(strings.ToLower(name), query) || seen[name] {
				continue
			}
			seen[name] = true
			summary := AppSummary{
				App:    App{Name: name, Bucket: bucket.Name},
				Status: "remote",
			}
			// 已装到本地的标成 installed，和本地搜索的口径一致。
			if app, err := s.App(ctx, name); err == nil {
				summary.App = app
				summary.Status = "installed"
			}
			out = append(out, summary)
			if len(out) >= cfg.MaxItems {
				notes = append(notes, fmt.Sprintf("结果达到上限 %d 条，缩小搜索词可看到更多", cfg.MaxItems))
				return out, notes, nil
			}
		}
	}
	if len(out) == 0 {
		notes = append(notes, "白名单 bucket 的远端索引里没有匹配 "+query+" 的 manifest")
	}
	notes = append(notes, "远端结果来自 GitHub 索引：安装前需要该 bucket 已克隆，否则 install 会失败")
	return out, notes, nil
}

// remoteNames 返回某个 bucket 的远端 manifest 名列表（带 TTL 缓存）。
func (s *Service) remoteNames(ctx context.Context, cfg RemoteIndexConfig, bucket, owner, repo string) ([]string, string) {
	now := s.now()
	s.remote.mu.Lock()
	cached, ok := s.remote.entries[bucket]
	s.remote.mu.Unlock()
	if ok && now.Sub(cached.fetchedAt) < cfg.TTL {
		return cached.names, cached.err
	}

	names, err := s.fetchRemoteNames(ctx, cfg, owner, repo)
	entry := remoteIndex{fetchedAt: now, names: names}
	if err != nil {
		entry.err = err.Error()
	}
	s.remote.mu.Lock()
	if s.remote.entries == nil {
		s.remote.entries = map[string]remoteIndex{}
	}
	s.remote.entries[bucket] = entry
	s.remote.mu.Unlock()
	return entry.names, entry.err
}

// fetchRemoteNames 抓一个 bucket 的 manifest 清单。
//
// 两步：先取仓库信息拿默认分支，再用 trees?recursive=1 取全量路径。
// 不用 contents API 是因为它对单目录有 1000 条上限，而 Scoop Main 有 1300+ manifest。
func (s *Service) fetchRemoteNames(ctx context.Context, cfg RemoteIndexConfig, owner, repo string) ([]string, error) {
	var info struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := s.getJSON(ctx, cfg, fmt.Sprintf("%s/repos/%s/%s", cfg.BaseURL, owner, repo), &info); err != nil {
		return nil, err
	}
	branch := strings.TrimSpace(info.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	var tree struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	treeURL := fmt.Sprintf("%s/repos/%s/%s/git/trees/%s?recursive=1",
		cfg.BaseURL, owner, repo, url.PathEscape(branch))
	if err := s.getJSON(ctx, cfg, treeURL, &tree); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(tree.Tree))
	for _, node := range tree.Tree {
		if node.Type != "blob" {
			continue
		}
		path := node.Path
		if !strings.HasPrefix(path, "bucket/") || !strings.HasSuffix(strings.ToLower(path), ".json") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(path, "bucket/"), ".json")
		if name == "" || strings.Contains(name, "/") {
			continue
		}
		names = append(names, name)
	}
	return names, nil
}

func (s *Service) getJSON(ctx context.Context, cfg RemoteIndexConfig, endpoint string, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "chiron-desktop-scoop-index")
	response, err := cfg.Client.Do(request)
	if err != nil {
		return fmt.Errorf("请求失败：%w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusForbidden && response.Header.Get("X-RateLimit-Remaining") == "0" {
		return fmt.Errorf("GitHub 限流（未认证 60 次/小时），稍后重试")
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("远端返回 %d", response.StatusCode)
	}
	// 索引最大几 MB，限制读取上限防被超大响应拖住。
	if err := json.NewDecoder(io.LimitReader(response.Body, maxRemoteIndexBytes)).Decode(target); err != nil {
		return fmt.Errorf("解析远端响应失败：%w", err)
	}
	return nil
}
