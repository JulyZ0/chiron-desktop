// Package endpoints 集中定义第三方服务的基线地址。
//
// 为什么单独一组：这些地址是**外部契约**，与产品身份（brand）不同——
// 它们会因镜像、代理、内网而需要覆盖，因此都必须支持环境变量。
// 硬编码在业务包里会导致"测试要改代码"、"内网无法替换"。
//
// 本包只依赖标准库，无可变全局：需要覆盖的项通过函数在调用时读取环境。
package endpoints

import "os"

// 环境变量名。
const (
	// EnvGitHubAPI 覆盖 GitHub API 基址（企业代理、镜像、mock）。
	EnvGitHubAPI = "CHIRON_GITHUB_API"
	// EnvReleaseDownload 覆盖 release 附件下载基址。
	EnvReleaseDownload = "CHIRON_RELEASE_DOWNLOAD_BASE"
)

// 默认基线。集中在此，便于审计"我们到底依赖哪些外部服务"。
const (
	// GitHubAPI 是 GitHub REST API 基址。
	GitHubAPI = "https://api.github.com"
	// GitHubWeb 是 GitHub 网页基址（release 页面与附件下载都挂在它下面）。
	GitHubWeb = "https://github.com"
	// GitHubReleases 是 release 附件下载基址模板（%s = owner/name）。
	GitHubReleases = "https://github.com/%s/releases/download"
	// GitLabWeb 是 GitLab 网页/API 基址（自建 GitLab 时用 CHIRON_GITLAB 覆盖）。
	GitLabWeb = "https://gitlab.com"
	// PlaywrightCDN 是 Playwright 浏览器构建的下载基址。
	PlaywrightCDN = "https://playwright.azureedge.net/builds"

	// OpenAIAPI 是 OpenAI 兼容接口的默认基址（自定义 provider 未填地址时使用）。
	OpenAIAPI = "https://api.openai.com/v1"
	// QQGraph 是 QQ 互联（OAuth 取 openid）的基址。
	QQGraph = "https://graph.qq.com"
	// WeixinOpenAuth 是微信公众号网页授权基址。
	WeixinOpenAuth = "https://open.weixin.qq.com"
	// DuckDuckGoHTML 是免密搜索回退的基址。
	DuckDuckGoHTML = "https://html.duckduckgo.com/html/"

	// SmsAliyun 是阿里云短信 API 端点。
	SmsAliyun = "https://dysmsapi.aliyuncs.com"
	// SmsTencent 是腾讯云短信 API 端点。
	SmsTencent = "https://sms.tencentcloudapi.com"

	// XerjDocs 是 xerj 插件的安装文档。
	XerjDocs = "https://xerj.org/docs/install"
)

// ReleaseURL 拼出某个仓库某个 tag 下某个附件的下载地址。
//
// 供"版本固定、带校验和"的下载清单使用：版本号与文件名仍写在调用处，
// 但主机名归这里管，切镜像时只改一处。
func ReleaseURL(repo, tag, asset string) string {
	return GitHubWeb + "/" + repo + "/releases/download/" + tag + "/" + asset
}

// GitHubAPIBase 返回 GitHub API 基址，可被环境变量覆盖。
func GitHubAPIBase(env func(string) string) string {
	if env == nil {
		env = os.Getenv
	}
	if value := env(EnvGitHubAPI); value != "" {
		return trimSlash(value)
	}
	return GitHubAPI
}

// ReleaseDownloadBase 返回 release 附件下载基址，可被环境变量覆盖。
func ReleaseDownloadBase(env func(string) string) string {
	if env == nil {
		env = os.Getenv
	}
	if value := env(EnvReleaseDownload); value != "" {
		return trimSlash(value)
	}
	return GitHubReleases
}

// trimSlash 去掉尾部斜杠，避免拼接出 `//`。
func trimSlash(value string) string {
	for len(value) > 0 && value[len(value)-1] == '/' {
		value = value[:len(value)-1]
	}
	return value
}
