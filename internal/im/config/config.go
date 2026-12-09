package config

type FeishuBotConfig struct {
	Enabled            bool
	Domain             string
	AppID              string
	AppSecret          string
	AppSecretEnv       string
	VerificationToken  string
	Mode               string
	WebhookPort        int
	RequireMention     bool
	OutboundMediaRoots []string
}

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

type WeixinBotConfig struct {
	Enabled        bool
	AccountID      string
	Token          string
	TokenEnv       string
	APIBase        string
	DataDir        string
	RequireMention bool
}

type QQBotConfig struct {
	Enabled        bool
	AppID          string
	AppSecret      string
	AppSecretEnv   string
	Sandbox        bool
	RequireMention bool
}
