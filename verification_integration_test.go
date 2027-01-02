//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/browser"
	"github.com/xpzouying/xiaohongshu-mcp/cookies"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

// 在本地拦截导航，覆盖业务请求结束后原页面仍可扫码、定时检查和发送失败。
func TestVerificationEmailLocal(t *testing.T) {
	const payload = "https://www.xiaohongshu.com/fixture/verify?id=test"
	matrix, err := qrcode.NewQRCodeWriter().EncodeWithoutHint(payload, gozxing.BarcodeFormat_QR_CODE, 200, 200)
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, matrix))
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	for _, mode := range []string{"search", "monitor", "failed", "reset", "replaced", "lost-session"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cookies.json")
			t.Setenv("COOKIES_PATH", path)
			store := cookies.NewLoadCookie(path)
			require.NoError(t, store.SaveCookies([]byte(`[{"name":"web_session","value":"old","domain":".xiaohongshu.com","path":"/","secure":true}]`)))
			s := NewXiaohongshuService()
			defer s.logins.reset()
			sent := make(chan string, 2)
			s.monitor = &loginMonitor{sendVerification: func(ctx context.Context, src string, deadline time.Time) error {
				sent <- src
				if mode == "failed" {
					return errors.New("SMTP unavailable")
				}
				return nil
			}}
			var visits atomic.Int32
			intercept := func(p *rod.Page) {
				router := p.Browser().HijackRequests()
				router.MustAdd("*", func(h *rod.Hijack) {
					h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
					switch h.Request.URL().Path {
					case "/search_result", "/explore":
						visits.Add(1)
						h.Response.SetBody(`<meta http-equiv="refresh" content="0;url=https://www.xiaohongshu.com/website-login/captcha?verifyType=124">`)
					case "/website-login/captcha":
						h.Response.SetBody(`<center>安全验证<br><img src="` + src + `"></center>`)
					case "/search_result/":
						cookie := "web_session=new; Path=/; Domain=.xiaohongshu.com; Secure; HttpOnly"
						if mode == "lost-session" {
							cookie += "; Max-Age=0"
						}
						h.Response.SetHeader("Set-Cookie", cookie)
						h.Response.SetBody(`<section class="note-item"><a class="cover">note</a></section>`)
					default:
						h.Response.SetBody("")
					}
				})
				go router.Run()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var page *rod.Page
			if mode == "monitor" {
				b := browser.NewBrowser(true)
				br := b.NewPage()
				intercept(br)
				_, err := s.loginWithBrowser(ctx, b, func(context.Context, string, time.Time) error { t.Fatal("不应发送登录码"); return nil })
				require.ErrorIs(t, err, xhserrors.ErrVerificationRequired)
				pages, err := br.Browser().Pages()
				require.NoError(t, err)
				page, err = pages.FindByURL("/website-login/captcha")
				require.NoError(t, err)
			} else {
				p, finish := s.openPage()
				page = p
				intercept(p)
				func() {
					defer finish()
					_, err := xiaohongshu.NewSearchAction(p).Search(ctx, "fixture")
					require.ErrorIs(t, err, xhserrors.ErrVerificationRequired)
				}()
			}
			cancel()
			select {
			case code := <-sent:
				data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(code, "data:image/png;base64,"))
				require.NoError(t, err)
				img, err := png.Decode(bytes.NewReader(data))
				require.NoError(t, err)
				require.Equal(t, img.Bounds().Dx(), img.Bounds().Dy())
				bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
				require.NoError(t, err)
				result, err := qrcode.NewQRCodeReader().DecodeWithoutHints(bitmap)
				require.NoError(t, err)
				require.Equal(t, payload, result.GetText())
			case <-time.After(6 * time.Second):
				t.Fatal("未收到安全验证邮件")
			}
			if mode == "reset" {
				require.NoError(t, s.DeleteCookies(t.Context()))
				require.NoFileExists(t, path)
				return
			}
			if mode != "failed" {
				require.True(t, s.logins.active())
				require.False(t, s.startVerification(page, func() {}, s.sessionInfo(), false))
				if mode == "replaced" {
					require.NoError(t, store.SaveCookies([]byte(`[{"name":"web_session","domain":".xiaohongshu.com","value":"another"}]`)))
				}
				require.NoError(t, page.Navigate("https://www.xiaohongshu.com/search_result/"))
			}
			require.Eventually(t, func() bool { return !s.logins.active() }, 6*time.Second, 25*time.Millisecond)
			data, err := store.LoadCookies()
			require.NoError(t, err)
			switch mode {
			case "replaced":
				require.Contains(t, string(data), "another")
			case "lost-session":
				require.Contains(t, string(data), "old")
			case "failed":
				require.Contains(t, string(data), "old")
				_, ok := s.logins.tryStart(func() {}, s.sessionInfo())
				require.True(t, ok)
			default:
				require.Contains(t, string(data), "new")
			}
			require.Equal(t, int32(1), visits.Load())
			require.Empty(t, sent)
		})
	}
}
