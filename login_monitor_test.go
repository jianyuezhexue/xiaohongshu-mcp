package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/cookies"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

func TestLoginMonitor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	t.Setenv("COOKIES_PATH", path)
	store := cookies.NewLoadCookie(path)
	ctx := t.Context()
	checks, sends := 0, 0
	loggedIn := true
	m := &loginMonitor{
		send: func(context.Context, string, time.Time) error {
			sends++
			if sends == 1 {
				return errors.New("SMTP unavailable")
			}
			return nil
		},
		check: func(ctx context.Context, send sendLoginCode) (*LoginQrcodeResponse, error) {
			checks++
			if !loggedIn {
				if err := send(ctx, "code", time.Now()); err != nil {
					return nil, err
				}
			}
			return &LoginQrcodeResponse{IsLoggedIn: loggedIn}, nil
		},
	}
	require.NoError(t, m.inspect(ctx))
	require.NoError(t, store.SaveSeed(42))
	require.NoError(t, m.inspect(ctx))
	require.Zero(t, checks)
	session := []byte(`[{"name":"web_session","domain":".xiaohongshu.com","value":"fixture"}]`)
	require.NoError(t, store.SaveCookies(session))
	require.NoError(t, m.inspect(ctx))
	require.Equal(t, 1, checks)
	require.Zero(t, sends)

	loggedIn = false
	require.ErrorContains(t, m.inspect(ctx), "SMTP unavailable")
	require.NoError(t, m.inspect(ctx))
	require.NoError(t, m.inspect(ctx))
	require.Equal(t, 2, sends)
	require.Equal(t, 3, checks)

	// 扫码保存的新会话再次过期时应独立提醒。
	require.NoError(t, store.SaveCookies(session))
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(path, later, later))
	require.NoError(t, m.inspect(ctx))
	require.Equal(t, 3, sends)
	require.NoError(t, store.DeleteCookies())
	require.NoError(t, m.inspect(ctx))
	require.Equal(t, 3, sends)
}

func TestLoginSignals(t *testing.T) {
	s := NewXiaohongshuService()
	s.monitor = &loginMonitor{wake: make(chan struct{}, 1)}
	for _, err := range []error{nil, context.DeadlineExceeded, xhserrors.ErrVerificationRequired} {
		require.Equal(t, err, s.observeLoginError(err))
	}
	require.Empty(t, s.monitor.wake)
	err := fmt.Errorf("search: %w", xhserrors.ErrLoginRequired)
	for range 10 {
		require.ErrorIs(t, s.observeLoginError(err), xhserrors.ErrLoginRequired)
	}
	require.Len(t, s.monitor.wake, 1)
}

func TestLoginMonitorRespectsPendingScan(t *testing.T) {
	s := NewXiaohongshuService()
	closed := false
	seq := s.logins.start(func() { closed = true })
	result, err := s.getLoginQrcode(t.Context(), func(context.Context, string, time.Time) error { t.Fatal("重复发信"); return nil })
	require.NoError(t, err)
	require.Nil(t, result)
	require.False(t, closed)
	s.logins.reset()
	require.True(t, closed)
	saved, err := s.logins.saveIfCurrent(seq, func() error { t.Fatal("已取消的会话不得写回"); return nil })
	require.NoError(t, err)
	require.False(t, saved)
}

func TestVerificationReminderDeduplication(t *testing.T) {
	s := NewXiaohongshuService()
	t.Setenv("COOKIES_PATH", filepath.Join(t.TempDir(), "cookies.json"))
	store := cookies.NewLoadCookie(cookies.GetCookiesFilePath())
	require.NoError(t, store.SaveCookies([]byte(`[{"name":"web_session","domain":".xiaohongshu.com","value":"old"}]`)))
	require.Nil(t, s.sessionInfo())
	s.monitor = &loginMonitor{sendVerification: func(context.Context, string, time.Time) error { t.Fatal("旧会话不得发信"); return nil }}
	info := s.sessionInfo()
	require.NotNil(t, info)
	seq, ok := s.logins.tryStart(func() {}, info)
	require.True(t, ok)
	s.logins.markVerificationSent(seq, info)
	s.logins.finish(seq)
	_, ok = s.logins.tryStart(func() {}, s.sessionInfo())
	require.False(t, ok, "定时检查不能重复发码")
	seq, ok = s.logins.tryStart(func() {}, nil)
	require.True(t, ok, "上一次等待结束后实际请求可以触发新码")
	s.logins.finish(seq)
	require.NoError(t, store.SaveCookies([]byte(`[{"name":"web_session","domain":".xiaohongshu.com","value":"another"}]`)))
	require.False(t, s.startVerification(nil, func() {}, info, false))
	_, ok = s.logins.tryStart(func() {}, s.sessionInfo())
	require.True(t, ok, "新会话独立提醒")
	s.logins.reset()
}

func TestConfigureLoginMonitor(t *testing.T) {
	s := NewXiaohongshuService()
	t.Setenv("XHS_LOGIN_EMAIL_TO", "")
	require.NoError(t, s.configureLoginMonitor())
	require.Nil(t, s.monitor)
	t.Setenv("XHS_LOGIN_EMAIL_TO", "admin@example.com")
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_USER", "sender@example.com")
	t.Setenv("SMTP_PASSWORD", "")
	t.Setenv("SMTP_FROM", "")
	t.Setenv("SMTP_PORT", "")
	t.Setenv("XHS_LOGIN_CHECK_INTERVAL", "")
	require.Error(t, s.configureLoginMonitor())
	t.Setenv("SMTP_PASSWORD", "fixture")
	require.NoError(t, s.configureLoginMonitor())
	require.Equal(t, 5*time.Minute, s.monitor.interval)
	t.Setenv("XHS_LOGIN_CHECK_INTERVAL", "10s")
	require.Error(t, s.configureLoginMonitor())
	t.Setenv("XHS_LOGIN_CHECK_INTERVAL", "2m")
	t.Setenv("SMTP_PORT", "587")
	require.NoError(t, s.configureLoginMonitor())
	require.Equal(t, 2*time.Minute, s.monitor.interval)
	t.Setenv("XHS_LOGIN_EMAIL_TO", "admin@example.com\r\nBcc: attacker@example.com")
	require.Error(t, s.configureLoginMonitor())
}

func TestLoginMonitorWakeAndRedirect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.json")
	t.Setenv("COOKIES_PATH", path)
	require.NoError(t, cookies.NewLoadCookie(path).SaveCookies([]byte(`[{"name":"web_session","domain":".xiaohongshu.com","value":"fixture"}]`)))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var checks, notices, codes atomic.Int32
		m := &loginMonitor{
			interval: 5 * time.Minute, wake: make(chan struct{}, 1),
			sendRedirectNotice: func(context.Context) error { notices.Add(1); return nil },
			send:               func(context.Context, string, time.Time) error { codes.Add(1); return nil },
			check: func(ctx context.Context, send sendLoginCode) (*LoginQrcodeResponse, error) {
				switch checks.Add(1) {
				case 1:
					return &LoginQrcodeResponse{IsLoggedIn: true}, nil
				case 2, 3:
					return nil, xiaohongshu.ErrLoginRegionRedirect
				case 4:
					return nil, errors.New("temporary failure")
				default:
					return &LoginQrcodeResponse{}, send(ctx, "qr", time.Now())
				}
			},
		}
		s := &XiaohongshuService{monitor: m}
		go m.run(ctx)
		synctest.Wait()
		require.Equal(t, 1, int(checks.Load()))
		s.observeLoginError(xhserrors.ErrLoginRequired)
		synctest.Wait()
		require.Equal(t, 1, int(notices.Load()))
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		require.Equal(t, 4, int(checks.Load()))
		require.Equal(t, 1, int(notices.Load()))
		require.Zero(t, int(codes.Load()))
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Equal(t, 1, int(codes.Load()))
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		require.Equal(t, 1, int(codes.Load()))
	})
}
