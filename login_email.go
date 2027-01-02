package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wneessen/go-mail"
)

type loginEmail struct {
	mu       sync.Mutex
	client   *mail.Client
	from, to string
}

func loginEmailFromEnv() (*loginEmail, error) {
	to := strings.TrimSpace(os.Getenv("XHS_LOGIN_EMAIL_TO"))
	if to == "" {
		return nil, nil
	}
	host := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	user, password := os.Getenv("SMTP_USER"), os.Getenv("SMTP_PASSWORD")
	from := strings.TrimSpace(os.Getenv("SMTP_FROM"))
	if from == "" {
		from = user
	}
	if host == "" || user == "" || password == "" {
		return nil, errors.New("登录提醒需要 SMTP_HOST、SMTP_USER 和 SMTP_PASSWORD")
	}
	port := 465
	if raw := os.Getenv("SMTP_PORT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("SMTP_PORT 无效")
		}
		port = n
	}
	opts := []mail.Option{
		mail.WithPort(port), mail.WithTimeout(20 * time.Second),
		mail.WithUsername(user), mail.WithPassword(password), mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover),
	}
	if port == 465 {
		opts = append(opts, mail.WithSSL())
	} else {
		opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory))
	}
	client, err := mail.NewClient(host, opts...)
	if err != nil {
		return nil, errors.New("SMTP 配置无效")
	}
	e := &loginEmail{client: client, from: from, to: to}
	_, err = e.envelope()
	return e, err
}

func (e *loginEmail) envelope() (*mail.Msg, error) {
	m := mail.NewMsg()
	if m.From(e.from) != nil || m.To(e.to) != nil || len(m.GetTo()) != 1 {
		return nil, errors.New("SMTP_FROM 和 XHS_LOGIN_EMAIL_TO 各需一个有效邮箱地址")
	}
	return m, nil
}

func (e *loginEmail) message(src string, deadline time.Time) (*mail.Msg, error) {
	return e.codeMessage(src, deadline, "登录已失效，请扫码恢复", "login.png",
		"请用原账号打开小红书 App，扫描下方二维码并确认登录。",
		"若二维码提前过期，请调用 get_login_qrcode 获取新码。")
}

func (e *loginEmail) sendVerification(ctx context.Context, src string, deadline time.Time) error {
	m, err := e.codeMessage(src, deadline, "需要安全验证，请扫码确认", "verification.png",
		"请用当前账号打开小红书 App，扫描下方二维码，核对提示后完成身份验证。",
		"若二维码过期，请在等待结束后重新执行一次触发验证的只读操作。服务不会自动重试原操作。")
	if err != nil {
		return err
	}
	return e.deliver(ctx, m)
}

func (e *loginEmail) codeMessage(src string, deadline time.Time, subject, filename, instruction, retry string) (*mail.Msg, error) {
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(src, prefix) || len(src) > 2<<20 {
		return nil, errors.New("登录二维码格式无效")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(src, prefix))
	if err != nil {
		return nil, errors.New("登录二维码解码失败")
	}
	if _, err = png.DecodeConfig(bytes.NewReader(data)); err != nil {
		return nil, errors.New("登录二维码不是有效的 PNG 图片")
	}
	m, err := e.envelope()
	if err != nil {
		return nil, err
	}
	m.Subject("小红书 MCP " + subject)
	until := deadline.In(time.FixedZone("UTC+8", 8*3600)).Format("01 月 02 日 15:04:05")
	m.SetBodyString(mail.TypeTextHTML, fmt.Sprintf(`<p>小红书 MCP %s。%s</p>
<p><img src="cid:%s" alt="小红书扫码确认"></p>
<p>服务将等待至北京时间 %s。%s</p>
<p>仅在确认这是你的服务时扫码，请勿转发。</p>`, subject, instruction, filename, until, retry))
	m.EmbedReadSeeker(filename, bytes.NewReader(data), mail.WithFileContentType("image/png"))
	return m, nil
}

func (e *loginEmail) sendRedirectNotice(ctx context.Context) error {
	m, err := e.envelope()
	if err != nil {
		return err
	}
	m.Subject("小红书 MCP 登录需要检查")
	m.SetBodyString(mail.TypeTextPlain, "登录检查被小红书重定向到 RedNote，暂时无法确认主站登录状态或获取主站二维码。请检查服务所在网络能否打开小红书网页版。服务会继续检查，取得登录二维码后会另发邮件。")
	return e.deliver(ctx, m)
}

func (e *loginEmail) send(ctx context.Context, src string, deadline time.Time) error {
	m, err := e.message(src, deadline)
	if err != nil {
		return err
	}
	return e.deliver(ctx, m)
}

func (e *loginEmail) deliver(ctx context.Context, m *mail.Msg) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.client.DialAndSendWithContext(ctx, m); err != nil {
		// SMTP 响应可能带有收件人或认证信息，避免原样写入日志。
		return errors.New("登录提醒发送失败，请检查 SMTP 连接、授权和邮箱地址")
	}
	return nil
}
