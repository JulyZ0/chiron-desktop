package capabilities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
)

// ReleaseSource 描述"从 GitHub 最新稳定版 release 的附件取包"。
//
// 为什么不在清单里写死下载地址：地址里带 tag，每次发版都会变。
// 让安装器在**安装时**查 `/releases/latest` 再拼地址，
// 清单就能长期有效，用户也总能拿到最新稳定版。
type ReleaseSource struct {
	// Repo 是 owner/name。
	Repo string `json:"repo"`
	// Asset 是资产名匹配式，支持 {version} {os} {arch} 占位。
	// 留空表示"挑第一个压缩包类资产"。
	Asset string `json:"asset,omitempty"`
}

// githubAPIBase 便于测试替换。
var githubAPIBase = endpoints.GitHubAPI

// releaseAsset 是 GitHub release 资产的最小字段集。
type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type releasePayload struct {
	TagName    string         `json:"tag_name"`
	Prerelease bool           `json:"prerelease"`
	Draft      bool           `json:"draft"`
	Assets     []releaseAsset `json:"assets"`
}

// ResolveReleaseAsset 查询 repo 的最新**稳定**版本，返回匹配资产的下载地址。
//
// GitHub 的 `/releases/latest` 本身就排除了草稿与预发布；这里再显式校验一次，
// 避免代理/镜像把它实现成"按时间最新的 release"。
func ResolveReleaseAsset(ctx context.Context, client *http.Client, source ReleaseSource) (string, string, error) {
	repo := strings.TrimSpace(source.Repo)
	if repo == "" {
		return "", "", errors.New("capabilities: release 源缺少 repo")
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", strings.TrimRight(githubAPIBase, "/"), repo)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	// GitHub API 要求带 User-Agent，缺了会 403。
	request.Header.Set("User-Agent", "chiron-capabilities")

	response, err := client.Do(request)
	if err != nil {
		return "", "", fmt.Errorf("capabilities: 查询 %s 最新版本失败：%w", repo, err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == http.StatusNotFound {
		return "", "", fmt.Errorf("capabilities: %s 还没有已发布的稳定版", repo)
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return "", "", fmt.Errorf("capabilities: 查询 %s 最新版本失败（HTTP %d）：%s",
			repo, response.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload releasePayload
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil {
		return "", "", fmt.Errorf("capabilities: 解析 %s 的 release 失败：%w", repo, err)
	}
	if payload.Draft || payload.Prerelease {
		return "", "", fmt.Errorf("capabilities: %s 的最新版本 %s 不是稳定版", repo, payload.TagName)
	}
	if len(payload.Assets) == 0 {
		return "", "", fmt.Errorf("capabilities: %s 的 %s 没有附件", repo, payload.TagName)
	}

	want := expandAssetPattern(source.Asset, payload.TagName)
	for _, asset := range payload.Assets {
		if want == "" || asset.Name == want {
			return asset.URL, payload.TagName, nil
		}
	}
	if want != "" {
		return "", "", fmt.Errorf("capabilities: %s 的 %s 里没有资产 %q", repo, payload.TagName, want)
	}
	return "", "", fmt.Errorf("capabilities: %s 的 %s 里没有可用资产", repo, payload.TagName)
}

// expandAssetPattern 替换资产名里的占位符。
func expandAssetPattern(pattern, tag string) string {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return ""
	}
	version := strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	replacer := strings.NewReplacer(
		"{version}", version,
		"{tag}", tag,
		"{os}", runtime.GOOS,
		"{arch}", runtime.GOARCH,
	)
	return replacer.Replace(trimmed)
}
