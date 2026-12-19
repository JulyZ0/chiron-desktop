package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	configpolicy "github.com/JulyZ0/chiron-desktop/internal/config/policy"
	"time"
)

const (
	CaptchaTurnstile = "turnstile"
	CaptchaRecaptcha = "recaptcha"
	CaptchaHCaptcha  = "hcaptcha"
	CaptchaTencent   = "tencent"
	CaptchaCustom    = "custom"
)

func CaptchaKnownProviders() []string {
	return []string{CaptchaTurnstile, CaptchaRecaptcha, CaptchaHCaptcha, CaptchaTencent, CaptchaCustom}
}

func IsKnownCaptchaProvider(p string) bool {
	switch p {
	case CaptchaTurnstile, CaptchaRecaptcha, CaptchaHCaptcha, CaptchaTencent, CaptchaCustom:
		return true
	}
	return false
}

// defaultCaptchaEndpoints 来自**唯一数据源** internal/config/policy/captcha.toml。
//
// 迁移说明：此前这里写死 4 个厂商的校验端点；企业内网常常要为
// Google/reCAPTCHA 走代理，写死在代码里就只能改代码发版。
var defaultCaptchaEndpoints = mustLoadCaptchaEndpoints()

// mustLoadCaptchaEndpoints 把数据文件里的 verify_url 收成 map。
func mustLoadCaptchaEndpoints() map[string]string {
	specs, err := configpolicy.LoadCaptcha()
	if err != nil {
		panic("auth: 加载验证码端点失败（internal/config/policy/captcha.toml）：" + err.Error())
	}
	out := make(map[string]string, len(specs))
	for id, spec := range specs {
		if spec.VerifyURL != "" {
			out[id] = spec.VerifyURL
		}
	}
	return out
}

type CaptchaConfig struct {
	Provider  string
	SiteKey   string
	Secret    string
	VerifyURL string
}

type CaptchaToken struct {
	Token   string
	Randstr string
}

var ErrCaptchaFailed = errors.New("captcha verification failed")

var ErrCaptchaUnreachable = errors.New("captcha provider unreachable")

type CaptchaVerifier interface {
	Verify(ctx context.Context, cfg *CaptchaConfig, tok *CaptchaToken, remoteIP string) error
}

type HTTPCaptchaVerifier struct {
	client *http.Client
}

func NewHTTPCaptchaVerifier() *HTTPCaptchaVerifier {
	return &HTTPCaptchaVerifier{client: &http.Client{Timeout: 10 * time.Second}}
}

func (v *HTTPCaptchaVerifier) endpoint(cfg *CaptchaConfig) (string, error) {
	if cfg.VerifyURL != "" {
		return cfg.VerifyURL, nil
	}
	ep, ok := defaultCaptchaEndpoints[cfg.Provider]
	if !ok {
		return "", fmt.Errorf("captcha: no default endpoint for provider %q", cfg.Provider)
	}
	return ep, nil
}

func (v *HTTPCaptchaVerifier) Verify(ctx context.Context, cfg *CaptchaConfig, tok *CaptchaToken, remoteIP string) error {
	if cfg == nil {
		return errors.New("captcha: nil config")
	}
	if !IsKnownCaptchaProvider(cfg.Provider) {
		return fmt.Errorf("captcha: unknown provider %q", cfg.Provider)
	}
	if cfg.Provider == CaptchaCustom && cfg.VerifyURL == "" {
		return errors.New("captcha: custom provider requires verify_url")
	}
	if tok == nil || strings.TrimSpace(tok.Token) == "" {
		return ErrCaptchaFailed
	}

	endpoint, err := v.endpoint(cfg)
	if err != nil {
		return err
	}

	switch cfg.Provider {
	case CaptchaTencent:
		return v.verifyTencent(ctx, endpoint, cfg, tok, remoteIP)
	case CaptchaCustom:
		return v.verifyCustom(ctx, endpoint, cfg, tok, remoteIP)
	default:
		return v.verifyFormJSON(ctx, endpoint, cfg, tok, remoteIP)
	}
}

func (v *HTTPCaptchaVerifier) verifyFormJSON(ctx context.Context, endpoint string, cfg *CaptchaConfig, tok *CaptchaToken, remoteIP string) error {
	form := url.Values{}
	form.Set("secret", cfg.Secret)
	form.Set("response", tok.Token)
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}

	body, err := v.post(ctx, endpoint, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCaptchaUnreachable, err)
	}
	var resp struct {
		Success bool `json:"success"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("captcha: malformed provider response: %w", err)
	}
	if !resp.Success {
		return ErrCaptchaFailed
	}
	return nil
}

func (v *HTTPCaptchaVerifier) verifyTencent(ctx context.Context, endpoint string, cfg *CaptchaConfig, tok *CaptchaToken, remoteIP string) error {
	if tok.Randstr == "" {
		return ErrCaptchaFailed
	}
	form := url.Values{}
	form.Set("aid", cfg.SiteKey)
	form.Set("AppSecretKey", cfg.Secret)
	form.Set("Ticket", tok.Token)
	form.Set("Randstr", tok.Randstr)
	form.Set("UserIP", remoteIP)

	body, err := v.post(ctx, endpoint, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCaptchaUnreachable, err)
	}
	var resp struct {
		Response string `json:"response"`
		ErrMSG   string `json:"err_msg"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("captcha: malformed tencent response: %w", err)
	}
	if resp.Response != "1" {
		return fmt.Errorf("%w: tencent err_msg=%q", ErrCaptchaFailed, resp.ErrMSG)
	}
	return nil
}

func (v *HTTPCaptchaVerifier) verifyCustom(ctx context.Context, endpoint string, cfg *CaptchaConfig, tok *CaptchaToken, remoteIP string) error {
	payload, err := json.Marshal(map[string]string{
		"secret":    cfg.Secret,
		"token":     tok.Token,
		"randstr":   tok.Randstr,
		"remote_ip": remoteIP,
	})
	if err != nil {
		return err
	}
	body, status, err := v.postStatus(ctx, endpoint, "application/json", strings.NewReader(string(payload)))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCaptchaUnreachable, err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("%w: custom endpoint status %d", ErrCaptchaFailed, status)
	}
	var resp struct {
		Success bool `json:"success"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("captcha: malformed custom response: %w", err)
	}
	if !resp.Success {
		return ErrCaptchaFailed
	}
	return nil
}

func (v *HTTPCaptchaVerifier) post(ctx context.Context, endpoint, contentType string, body io.Reader) ([]byte, error) {
	data, _, err := v.postStatus(ctx, endpoint, contentType, body)
	return data, err
}

func (v *HTTPCaptchaVerifier) postStatus(ctx context.Context, endpoint, contentType string, body io.Reader) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}
