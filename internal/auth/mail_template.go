package auth


import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"strings"
)

const (
	MailVarCode       = "Code"
	MailVarSiteName   = "SiteName"
	MailVarAction     = "Action"
	MailVarTTLMinutes = "TTLMinutes"
	MailVarURL        = "URL"
	MailVarEmail      = "Email"
	MailVarName       = "Name"
	MailVarIP         = "IP"
)

const (
	DefaultMailCodeSubject = "{{.SiteName}} 验证码"
	DefaultMailCodeBody    = `<div style="font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;font-size:14px;color:#333">
  <p>您好，</p>
  <p>您正在{{.Action}}，验证码为：</p>
  <p style="font-size:28px;font-weight:700;letter-spacing:4px;color:#111">{{.Code}}</p>
  <p>验证码 {{.TTLMinutes}} 分钟内有效，请勿泄露给他人。</p>
  <p>若非本人操作，请忽略本邮件。</p>
  <hr style="border:none;border-top:1px solid #eee;margin:20px 0">
  <p style="color:#999;font-size:12px">此邮件由 {{.SiteName}} 自动发送，请勿直接回复。</p>
</div>`

	DefaultMailWelcomeSubject = "欢迎加入 {{.SiteName}}"
	DefaultMailWelcomeBody    = `<div style="font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;font-size:14px;color:#333">
  <p>{{.Name}} 您好，</p>
  <p>您的账号 <b>{{.Email}}</b> 已创建成功，欢迎使用 {{.SiteName}}。</p>
  <p><a href="{{.URL}}" style="color:#4f46e5">立即开始使用</a></p>
  <hr style="border:none;border-top:1px solid #eee;margin:20px 0">
  <p style="color:#999;font-size:12px">此邮件由 {{.SiteName}} 自动发送，请勿直接回复。</p>
</div>`

	DefaultMailResetSubject = "{{.SiteName}} 密码重置"
	DefaultMailResetBody    = `<div style="font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;font-size:14px;color:#333">
  <p>您好，</p>
  <p>我们收到了针对账号 <b>{{.Email}}</b> 的密码重置请求。</p>
  <p><a href="{{.URL}}" style="color:#4f46e5">重置密码</a>（{{.TTLMinutes}} 分钟内有效，仅可使用一次）</p>
  <p>若非本人操作，请忽略本邮件，您的密码不会被修改。</p>
  <hr style="border:none;border-top:1px solid #eee;margin:20px 0">
  <p style="color:#999;font-size:12px">此邮件由 {{.SiteName}} 自动发送，请勿直接回复。</p>
</div>`

	DefaultMailVerifySubject = "{{.SiteName}} 邮箱验证"
)

var ErrMailTemplateInvalid = errors.New("mail: invalid template")

func RenderMailTemplate(subjectTpl, bodyTpl string, vars map[string]string) (subject, body string, err error) {
	subject, err = renderMailPiece("subject", subjectTpl, vars)
	if err != nil {
		return "", "", err
	}
	subject = strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(subject))
	body, err = renderMailPiece("body", bodyTpl, vars)
	if err != nil {
		return "", "", err
	}
	return subject, body, nil
}

func renderMailPiece(name, tpl string, vars map[string]string) (string, error) {
	t, err := template.New(name).Option("missingkey=zero").Parse(tpl)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", ErrMailTemplateInvalid, name, err)
	}
	data := make(map[string]string, len(vars))
	for k, v := range vars {
		data[k] = v
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("%w: %s: %v", ErrMailTemplateInvalid, name, err)
	}
	return buf.String(), nil
}

func ValidateMailTemplate(tpl string) error {
	if strings.TrimSpace(tpl) == "" {
		return nil
	}
	if _, err := template.New("check").Option("missingkey=zero").Parse(tpl); err != nil {
		return fmt.Errorf("%w: %v", ErrMailTemplateInvalid, err)
	}
	return nil
}

func GenerateMailCode(n int) (string, error) {
	return GenerateSmsCode(n)
}
