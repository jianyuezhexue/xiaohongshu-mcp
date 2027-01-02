package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/xpzouying/xiaohongshu-mcp/cookies"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

type sendLoginCode func(context.Context, string, time.Time) error

// 每个实例只有一个检查协程。业务请求只投递信号，不等待浏览器或邮件服务器。
type loginMonitor struct {
	wake               chan struct{}
	interval           time.Duration
	send               sendLoginCode
	sendVerification   sendLoginCode
	check              func(context.Context, sendLoginCode) (*LoginQrcodeResponse, error)
	notified           os.FileInfo
	sendRedirectNotice func(context.Context) error
	redirectNotified   bool
}

func (s *XiaohongshuService) configureLoginMonitor() error {
	email, err := loginEmailFromEnv()
	if err != nil || email == nil {
		return err
	}
	interval := 5 * time.Minute
	if raw := os.Getenv("XHS_LOGIN_CHECK_INTERVAL"); raw != "" {
		interval, err = time.ParseDuration(raw)
		if err != nil || interval < time.Minute {
			return errors.New("XHS_LOGIN_CHECK_INTERVAL 需为至少 1m 的时间间隔")
		}
	}
	s.monitor = &loginMonitor{
		wake: make(chan struct{}, 1), interval: interval, check: s.getLoginQrcode,
		send: email.send, sendVerification: email.sendVerification, sendRedirectNotice: email.sendRedirectNotice,
	}
	return nil
}

func (s *XiaohongshuService) observeLoginError(err error) error {
	if s.monitor != nil && errors.Is(err, xhserrors.ErrLoginRequired) {
		select {
		case s.monitor.wake <- struct{}{}:
		default:
		}
	}
	return err
}

func (m *loginMonitor) run(ctx context.Context) {
	logrus.Infof("登录邮件提醒已启用，空闲检查间隔 %s", m.interval)
	timer := time.NewTimer(0)
	defer timer.Stop()
	var retryAt time.Time
	backoff := time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-m.wake:
			if time.Now().Before(retryAt) {
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		delay := m.interval
		if err := m.inspect(ctx); err != nil && ctx.Err() == nil {
			logrus.Warnf("登录提醒检查未完成: %v", err)
			delay = backoff
			if errors.Is(err, xhserrors.ErrVerificationRequired) {
				delay = max(m.interval, 15*time.Minute)
			}
			retryAt = time.Now().Add(delay)
			backoff = min(backoff*2, 15*time.Minute)
		} else {
			backoff = time.Minute
		}
		timer.Reset(delay)
	}
}

func (m *loginMonitor) inspect(ctx context.Context) (err error) {
	// rod 的 Must 系列会 panic，后台检查失败不能中断 MCP 服务。
	defer func() {
		if recover() != nil {
			err = errors.New("登录检查浏览器异常")
		}
	}()
	path := cookies.GetCookiesFilePath()
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		m.notified = nil
		m.redirectNotified = false
		return nil
	}
	if err != nil {
		return err
	}
	// 扫码成功会重写会话文件。未重新登录前不重复发信或反复打开登录页。
	if sameSession(info, m.notified) {
		return nil
	}
	ok, err := hasLoginSession(path)
	if err != nil || !ok {
		return err
	}
	return m.checkSession(ctx, info)
}

func sameSession(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size()
}

func hasLoginSession(path string) (bool, error) {
	raw, err := cookies.NewLoadCookie(path).LoadCookies()
	if err != nil {
		return false, err
	}
	return containsWebSession(raw)
}

func containsWebSession(raw []byte) (bool, error) {
	var jar []struct{ Name, Value, Domain string }
	if err := json.Unmarshal(raw, &jar); err != nil {
		return false, errors.New("无法读取登录会话")
	}
	// 首次启动可能只有 seed，用户主动清空会话后也不应收到失效提醒。
	for _, c := range jar {
		if c.Name == "web_session" && c.Value != "" {
			switch c.Domain {
			case ".xiaohongshu.com", "xiaohongshu.com", "www.xiaohongshu.com":
				return true, nil
			}
		}
	}
	return false, nil
}

func (m *loginMonitor) checkSession(ctx context.Context, info os.FileInfo) error {
	checkCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	result, err := m.check(checkCtx, m.send)
	if errors.Is(err, xiaohongshu.ErrLoginRegionRedirect) {
		if !m.redirectNotified {
			if err := m.sendRedirectNotice(checkCtx); err != nil {
				return err
			}
			m.redirectNotified = true
			logrus.Warn("小红书跳转到 RedNote，已发送登录检查提醒")
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查会话或发送二维码失败: %w", err)
	}
	if result == nil {
		return nil
	}
	m.redirectNotified = false
	if !result.IsLoggedIn {
		m.notified = info
		logrus.Info("小红书登录已失效，已发送扫码邮件")
	}
	return nil
}
