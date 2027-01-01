//go:build integration

package xiaohongshu

import (
	"context"
	"fmt"
	"testing"

	"github.com/go-rod/rod"
	"github.com/stretchr/testify/require"
)

func TestFollowUserLocal(t *testing.T) {
	b := newSearchFixtureBrowser(t)
	const nav = `<div class="user"><a class="link-wrapper" href="/user/profile/me">我</a></div>`
	const button = `<button class="follow-button" onclick="this.textContent='已关注'"><span>关注</span></button>`
	for _, tc := range []struct {
		name, nav, button, wantErr string
		dryRun, following, clicked bool
	}{
		{name: "关注一次", nav: nav, button: button, following: true, clicked: true},
		{name: "预览", nav: nav, button: button, dryRun: true},
		{name: "已关注", nav: nav, button: `<button class="follow-button">已关注</button>`, following: true},
		{name: "未登录", button: button, wantErr: "登录"},
		{name: "自己", nav: `<a class="bottom-channel" href="/user/profile/author">我</a>`, button: button, wantErr: "自己"},
		{name: "登录弹窗", nav: nav + `<div class="login-modal reds-modal-open"></div>`, button: button, wantErr: "登录"},
		{name: "状态未知", nav: nav, button: `<button class="follow-button">取消关注</button>`, wantErr: "无法识别"},
		{name: "多个按钮", nav: nav, button: button + button, wantErr: "唯一"},
		{name: "禁用", nav: nav, button: `<button class="follow-button" disabled>关注</button>`, wantErr: "不可用"},
		{name: "状态未改变时不重试", nav: nav, button: `<button class="follow-button">关注</button>`, clicked: true, wantErr: "dry_run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := b.MustPage()
			defer page.Close()
			router := page.HijackRequests()
			router.MustAdd("*", func(h *rod.Hijack) {
				h.OnError = func(error) {}
				h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
				h.Response.SetBody(fmt.Sprintf(`<!doctype html><meta charset="utf-8">
				<body class="main-container" onclick="count.textContent=Number(count.textContent)+1">
				%s<div class="user-page"><div class="user-info">
				<div class="user-name">测试作者</div><div class="user-interactions">关注</div>
				<div class="info-right-area"><button>发消息</button>%s</div></div></div>
				<div id="count">0</div></body>`, tc.nav, tc.button))
			})
			go router.Run()
			defer func() { _ = router.Stop() }()
			got, err := NewUserProfileAction(page).Follow(context.Background(), "author", "fixture", tc.dryRun)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Nil(t, got)
			} else {
				require.NoError(t, err)
				require.Equal(t, &FollowResult{UserID: "author", Nickname: "测试作者", Following: tc.following, Skipped: !tc.clicked, DryRun: tc.dryRun}, got)
			}
			wantClicks := "0"
			if tc.clicked {
				wantClicks = "1"
			}
			require.Equal(t, wantClicks, page.MustElement("#count").MustText())
		})
	}
}
