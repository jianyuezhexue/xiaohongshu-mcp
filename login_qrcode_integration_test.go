//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/defaults"
	"github.com/go-rod/rod/lib/proto"
	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/browser"
	"github.com/xpzouying/xiaohongshu-mcp/configs"
	"github.com/xpzouying/xiaohongshu-mcp/cookies"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

func TestLoginQrcodeClosesBrowserOnNavigationPanic(t *testing.T) {
	// 首次下载浏览器的时间不计入取码超时。
	_, err := browser.EnsureBrowser()
	require.NoError(t, err)

	var sawNavigation atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect && r.Host == "www.xiaohongshu.com:443" {
			sawNavigation.Store(true)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()

	oldProxy, oldDir := configs.Proxy(), defaults.Dir
	defer func() {
		configs.SetProxy(oldProxy)
		defaults.Dir = oldDir
	}()
	configs.SetProxy(proxy.URL)
	profileDir := t.TempDir()
	defaults.Dir = profileDir
	t.Setenv("COOKIES_PATH", filepath.Join(t.TempDir(), "cookies.json"))

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	require.Panics(t, func() { NewXiaohongshuService().GetLoginQrcode(ctx) })
	require.True(t, sawNavigation.Load())
	// rod 在浏览器退出后才删除 profile。
	_, err = os.Lstat(profileDir)
	require.ErrorIs(t, err, os.ErrNotExist)
}

// 拦截全部页面请求，模拟扫码前后的页面、Cookie 和跳转，不使用真实账号。
func TestLoginEmailScanLocal(t *testing.T) {
	for _, mode := range []string{"expired", "active", "captcha", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cookies.json")
			t.Setenv("COOKIES_PATH", path)
			store := cookies.NewLoadCookie(path)
			require.NoError(t, store.SaveCookies([]byte(`[{"name":"web_session","domain":".xiaohongshu.com","path":"/","value":"old","secure":true}]`)))
			src := testLoginImage(t)
			b := browser.NewBrowser(true)
			br := b.NewPage().Browser()
			router := br.HijackRequests()
			const signedIn = `<div class="main-container"><div class="user"><div class="link-wrapper"><div class="channel">me</div></div></div></div>`
			router.MustAdd("*", func(h *rod.Hijack) {
				h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
				u := h.Request.URL()
				if u.Path == "/explore" && (mode == "captcha" || mode == "redirect") {
					dest := "https://www.xiaohongshu.com/website-login/captcha"
					if mode == "redirect" {
						dest = "https://www.rednote.com/home"
					}
					h.Response.SetBody(`<meta http-equiv="refresh" content="0;url=` + dest + `">`)
					return
				}
				if u.Path == "/confirmed" || mode == "active" {
					h.Response.SetHeader("Set-Cookie", "web_session=new; Path=/; Domain=.xiaohongshu.com; Secure; HttpOnly")
					h.Response.SetBody(signedIn)
					return
				}
				h.Response.SetBody(`<div class="login-container"><img class="qrcode-img" src="` + src + `"></div>`)
			})
			go router.Run()
			s := NewXiaohongshuService()
			defer s.logins.reset()
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			sent := 0
			res, err := s.loginWithBrowser(ctx, b, func(ctx context.Context, image string, deadline time.Time) error {
				sent++
				require.Equal(t, src, image)
				require.WithinDuration(t, time.Now().Add(4*time.Minute), deadline, 2*time.Second)
				return nil
			})
			if mode != "expired" {
				require.Zero(t, sent)
				require.False(t, s.logins.active())
				switch mode {
				case "active":
					require.NoError(t, err)
					require.True(t, res.IsLoggedIn)
				case "captcha":
					require.ErrorIs(t, err, xhserrors.ErrVerificationRequired)
				case "redirect":
					require.ErrorIs(t, err, xiaohongshu.ErrLoginRegionRedirect)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, sent)
			require.True(t, s.logins.active())
			pages, err := br.Pages()
			require.NoError(t, err)
			page, err := pages.FindByURL("/explore")
			require.NoError(t, err)
			require.NoError(t, page.Context(ctx).Navigate("https://www.xiaohongshu.com/confirmed"))
			require.Eventually(t, func() bool { return !s.logins.active() }, 5*time.Second, 25*time.Millisecond)
			data, err := store.LoadCookies()
			require.NoError(t, err)
			var jar []*proto.NetworkCookie
			require.NoError(t, json.Unmarshal(data, &jar))
			require.Len(t, jar, 1)
			require.Equal(t, "new", jar[0].Value)
		})
	}
}
