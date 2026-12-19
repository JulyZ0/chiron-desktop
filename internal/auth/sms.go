package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	endpoints "github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	SmsAliyun  = "aliyun"
	SmsTencent = "tencent"
	SmsCustom  = "custom"
)

func SmsKnownProviders() []string {
	return []string{SmsAliyun, SmsTencent, SmsCustom}
}

func IsKnownSmsProvider(p string) bool {
	switch p {
	case SmsAliyun, SmsTencent, SmsCustom:
		return true
	}
	return false
}

const (
	DefaultSmsAliyunEndpoint  = endpoints.SmsAliyun
	DefaultSmsTencentEndpoint = endpoints.SmsTencent
)

type SmsConfig struct {
	Provider        string
	SignName        string
	TemplateID      string
	AccessKeyID     string
	AccessKeySecret string
	Endpoint        string
}

var ErrSmsSendFailed = errors.New("sms provider rejected the request")

var ErrSmsUnreachable = errors.New("sms provider unreachable")

type SmsSender interface {
	Send(ctx context.Context, cfg *SmsConfig, phone, code string) error
}

type HTTPSmsSender struct {
	client *http.Client
}

func NewHTTPSmsSender() *HTTPSmsSender {
	return &HTTPSmsSender{client: &http.Client{Timeout: 10 * time.Second}}
}

func (s *HTTPSmsSender) Send(ctx context.Context, cfg *SmsConfig, phone, code string) error {
	if cfg == nil {
		return errors.New("sms: nil config")
	}
	if !IsKnownSmsProvider(cfg.Provider) {
		return fmt.Errorf("sms: unknown provider %q", cfg.Provider)
	}
	if phone == "" || code == "" {
		return errors.New("sms: phone and code are required")
	}
	switch cfg.Provider {
	case SmsAliyun:
		return s.sendAliyun(ctx, cfg, phone, code)
	case SmsTencent:
		return s.sendTencent(ctx, cfg, phone, code)
	default:
		return s.sendCustom(ctx, cfg, phone, code)
	}
}

func aliyunPercentEncode(s string) string {
	encoded := url.QueryEscape(s)
	encoded = strings.ReplaceAll(encoded, "+", "%20")
	encoded = strings.ReplaceAll(encoded, "*", "%2A")
	encoded = strings.ReplaceAll(encoded, "%7E", "~")
	return encoded
}

func aliyunSign(secret, stringToSign string) string {
	mac := hmac.New(sha1.New, []byte(secret+"&"))
	mac.Write([]byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (s *HTTPSmsSender) sendAliyun(ctx context.Context, cfg *SmsConfig, phone, code string) error {
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = DefaultSmsAliyunEndpoint
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	templateParam, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		return err
	}
	params := map[string]string{
		"AccessKeyId":      cfg.AccessKeyID,
		"Action":           "SendSms",
		"Format":           "JSON",
		"PhoneNumbers":     phone,
		"RegionId":         "cn-hangzhou",
		"SignName":         cfg.SignName,
		"SignatureMethod":  "HMAC-SHA1",
		"SignatureNonce":   hex.EncodeToString(nonce),
		"SignatureVersion": "1.0",
		"TemplateCode":     cfg.TemplateID,
		"TemplateParam":    string(templateParam),
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"Version":          "2017-05-25",
	}

	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, aliyunPercentEncode(k)+"="+aliyunPercentEncode(params[k]))
	}
	canonicalQuery := strings.Join(pairs, "&")
	stringToSign := "POST&" + aliyunPercentEncode("/") + "&" + aliyunPercentEncode(canonicalQuery)
	params["Signature"] = aliyunSign(cfg.AccessKeySecret, stringToSign)

	form := url.Values{}
	for k, v := range params {
		form.Set(k, v)
	}
	body, err := s.post(ctx, endpoint, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSmsUnreachable, err)
	}
	var resp struct {
		Code      string `json:"Code"`
		Message   string `json:"Message"`
		BizID     string `json:"BizId"`
		RequestId string `json:"RequestId"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("sms: malformed aliyun response: %w", err)
	}
	if resp.Code != "OK" {
		return fmt.Errorf("%w: aliyun Code=%s Message=%s", ErrSmsSendFailed, resp.Code, resp.Message)
	}
	return nil
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func (s *HTTPSmsSender) sendTencent(ctx context.Context, cfg *SmsConfig, phone, code string) error {
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = DefaultSmsTencentEndpoint
	}
	host := endpoint
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		host = u.Host
	}

	tel := strings.TrimPrefix(phone, "+")
	payload, err := json.Marshal(map[string]any{
		"PhoneNumberSet":   []string{tel},
		"SmsSdkAppId":      cfg.AccessKeyID,
		"SignName":         cfg.SignName,
		"TemplateId":       cfg.TemplateID,
		"TemplateParamSet": []string{code},
	})
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	timestamp := fmt.Sprintf("%d", now.Unix())
	date := now.Format("2006-01-02")
	action := strings.ToLower("SendSms")
	hashedPayload := fmt.Sprintf("%x", sha256.Sum256(payload))
	canonicalRequest := strings.Join([]string{
		"POST", "/", "",
		"content-type:application/json; charset=utf-8",
		"host:" + host,
		"x-tc-action:" + action,
		"",
		"content-type;host;x-tc-action",
		hashedPayload,
	}, "\n")
	canonicalHash := fmt.Sprintf("%x", sha256.Sum256([]byte(canonicalRequest)))
	stringToSign := strings.Join([]string{
		"TC3-HMAC-SHA256", timestamp,
		date + "/sms/tc3_request", canonicalHash,
	}, "\n")

	secretDate := hmacSHA256([]byte("TC3"+cfg.AccessKeySecret), []byte(date))
	secretService := hmacSHA256(secretDate, []byte("sms"))
	secretSigning := hmacSHA256(secretService, []byte("tc3_request"))
	signature := hex.EncodeToString(hmacSHA256(secretSigning, []byte(stringToSign)))
	authorization := fmt.Sprintf(
		"TC3-HMAC-SHA256 Credential=%s/%s/sms/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=%s",
		cfg.AccessKeyID, date, signature)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Host", host)
	req.Header.Set("X-TC-Action", "SendSms")
	req.Header.Set("X-TC-Timestamp", timestamp)
	req.Header.Set("X-TC-Version", "2021-01-11")
	req.Header.Set("Authorization", authorization)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSmsUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSmsUnreachable, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: tencent endpoint status %d", ErrSmsSendFailed, resp.StatusCode)
	}
	var tr struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
			SendStatusSet []struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"SendStatusSet"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(data, &tr); err != nil {
		return fmt.Errorf("sms: malformed tencent response: %w", err)
	}
	if tr.Response.Error != nil {
		return fmt.Errorf("%w: tencent %s: %s", ErrSmsSendFailed,
			tr.Response.Error.Code, tr.Response.Error.Message)
	}
	for _, st := range tr.Response.SendStatusSet {
		if st.Code != "Ok" {
			return fmt.Errorf("%w: tencent send status %s: %s", ErrSmsSendFailed, st.Code, st.Message)
		}
	}
	if len(tr.Response.SendStatusSet) == 0 {
		return fmt.Errorf("%w: tencent empty SendStatusSet", ErrSmsSendFailed)
	}
	return nil
}

func (s *HTTPSmsSender) sendCustom(ctx context.Context, cfg *SmsConfig, phone, code string) error {
	if cfg.Endpoint == "" {
		return errors.New("sms: custom provider requires endpoint")
	}
	payload, err := json.Marshal(map[string]string{
		"access_key_id":     cfg.AccessKeyID,
		"access_key_secret": cfg.AccessKeySecret,
		"phone":             phone,
		"code":              code,
		"sign_name":         cfg.SignName,
		"template_id":       cfg.TemplateID,
	})
	if err != nil {
		return err
	}
	body, status, err := s.postStatus(ctx, cfg.Endpoint, "application/json", strings.NewReader(string(payload)))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSmsUnreachable, err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("%w: custom endpoint status %d", ErrSmsSendFailed, status)
	}
	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("sms: malformed custom response: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("%w: %s", ErrSmsSendFailed, resp.Message)
	}
	return nil
}

func (s *HTTPSmsSender) post(ctx context.Context, endpoint, contentType string, body io.Reader) ([]byte, error) {
	data, _, err := s.postStatus(ctx, endpoint, contentType, body)
	return data, err
}

func (s *HTTPSmsSender) postStatus(ctx context.Context, endpoint, contentType string, body io.Reader) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := s.client.Do(req)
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

func ValidateSmsPhone(phone string) bool {
	p := strings.TrimSpace(phone)
	if p == "" || len(p) > 21 {
		return false
	}
	if p[0] == '+' {
		p = p[1:]
	}
	if len(p) < 5 || len(p) > 20 {
		return false
	}
	for _, c := range p {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func NormalizeSmsPhone(phone string) string {
	return strings.TrimSpace(phone)
}

func GenerateSmsCode(n int) (string, error) {
	if n < 4 || n > 8 {
		return "", errors.New("sms: code length must be 4-8")
	}
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i, b := range buf {
		out[i] = '0' + b%10
	}
	return string(out), nil
}
