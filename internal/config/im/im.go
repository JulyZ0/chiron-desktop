// Package im 集中管理企业 IM 平台（钉钉 / QQ / 微信）的 API 基址。
//
// 为什么集中：这些地址此前散在三个 IM 包的 const 块里，而企业内网经常需要
// 走代理或私有网关。集中的另一层价值是"我们依赖哪些外部 IM 服务"可以一眼看全。
//
// 设计取舍：只把**基址**做成可覆盖，具体路径（/gettoken、/v1.0/... ）留在业务包里。
// 路径与协议一一绑定，改了就不是这家平台了；基址才是会因部署环境变化的量。
package im

import "os"

// 环境变量名。
const (
	EnvDingTalkAPI  = "CHIRON_IM_DINGTALK_API"
	EnvDingTalkOAPI = "CHIRON_IM_DINGTALK_OAPI"
	EnvQQAPI        = "CHIRON_IM_QQ_API"
	EnvQQSandbox    = "CHIRON_IM_QQ_SANDBOX"
	EnvQQToken      = "CHIRON_IM_QQ_TOKEN"
	EnvWeixinAPI    = "CHIRON_IM_WEIXIN_API"
)

// Endpoints 是各平台的 API 基址（不含路径）。
type Endpoints struct {
	// DingTalkAPI 对接钉钉新版开放平台（api.dingtalk.com）。
	DingTalkAPI string
	// DingTalkOAPI 对接待版开放平台（oapi.dingtalk.com，gettoken 等老接口）。
	DingTalkOAPI string
	// QQAPI 是 QQ 机器人正式环境基址。
	QQAPI string
	// QQSandbox 是 QQ 机器人沙箱基址。
	QQSandbox string
	// QQToken 是 QQ 机器人取 token 的基址。
	QQToken string
	// WeixinAPI 是微信客服（ilinkai）基址。
	WeixinAPI string
}

// Default 返回内置默认基址。
func Default() Endpoints {
	return Endpoints{
		DingTalkAPI:  "https://api.dingtalk.com",
		DingTalkOAPI: "https://oapi.dingtalk.com",
		QQAPI:        "https://api.sgroup.qq.com",
		QQSandbox:    "https://sandbox.api.sgroup.qq.com",
		QQToken:      "https://bots.qq.com",
		WeixinAPI:    "https://ilinkai.weixin.qq.com",
	}
}

// Load 返回应用了环境变量覆盖的基址。
//
// 空值或空白值视为"没设置"，保留默认——避免一次误设让 IM 全部指向空地址。
func Load(env func(string) string) Endpoints {
	if env == nil {
		env = os.Getenv
	}
	endpoints := Default()
	apply := func(key string, target *string) {
		if value := trimSpace(env(key)); value != "" {
			*target = value
		}
	}
	apply(EnvDingTalkAPI, &endpoints.DingTalkAPI)
	apply(EnvDingTalkOAPI, &endpoints.DingTalkOAPI)
	apply(EnvQQAPI, &endpoints.QQAPI)
	apply(EnvQQSandbox, &endpoints.QQSandbox)
	apply(EnvQQToken, &endpoints.QQToken)
	apply(EnvWeixinAPI, &endpoints.WeixinAPI)
	return endpoints
}

// Current 是进程启动时解析一次的基址。
//
// 只读导出值：IM 客户端在长连接里反复使用它，改成每次调用 Load 会引入
// 不必要的环境读取；而运行期改环境变量本来也不该改变已建立的连接。
var Current = Load(os.Getenv)

func trimSpace(value string) string {
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\t') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\t') {
		end--
	}
	return value[start:end]
}
