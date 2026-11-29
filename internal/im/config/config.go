// Package config 保存 IM 适配器的纯配置结构。
//
// 为什么不复用 Chiron 的主配置：适配器需要的是"每个连接一份"的运行时配置，
// 而主配置是进程级、从 env/文件加载一次的。把两者混在一起会让"在设置页改一个
// 连接"变成重启整个网关才能生效。
package config

// FeishuBotConfig 是飞书/Lark 自建应用适配器配置。
//
// AppSecret 与 AppSecretEnv 二选一：设置页写入的连接用 AppSecret（已解密），
// 无头部署仍可用环境变量。AppSecret 优先，避免环境里残留的旧值覆盖用户刚保存的值。
type FeishuBotConfig struct {
	Enabled            bool
	Domain             string // feishu（默认）| lark
	AppID              string
	AppSecret          string
	AppSecretEnv       string
	VerificationToken  string
	Mode               string // websocket（默认用于 Chiron）| webhook
	WebhookPort        int
	RequireMention     bool
	OutboundMediaRoots []string
}

// DingtalkBotConfig 是钉钉机器人配置。
//
// 两种模式共用这一份结构：
//   - Stream（ClientID + ClientSecret）：可接收消息、双向对话；
//   - Webhook（WebhookURL + SignSecret）：自定义机器人只能发送，用于通知。
//
// 空字段被忽略，因此调用方按模式只填其中一组。
type DingtalkBotConfig struct {
	Enabled        bool
	ClientID       string
	ClientSecret   string
	ClientIDEnv    string
	SecretEnv      string
	BotName        string
	RequireMention bool
	WebhookURL     string
	SignSecret     string
}

// WeixinBotConfig 是微信 iLink Bot 配置。
type WeixinBotConfig struct {
	Enabled   bool
	AccountID string
	Token     string
	TokenEnv  string
	APIBase   string
	DataDir   string
}

// QQBotConfig 是 QQ 官方 Bot API v2 配置。
type QQBotConfig struct {
	Enabled      bool
	AppID        string
	AppSecret    string
	AppSecretEnv string
	Sandbox      bool
}
