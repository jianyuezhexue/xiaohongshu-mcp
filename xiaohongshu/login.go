package xiaohongshu

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/pkg/errors"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
)

var ErrLoginRegionRedirect = errors.New("小红书跳转到了 RedNote，无法确认主站登录状态")

type LoginAction struct {
	page *rod.Page
}

func NewLogin(page *rod.Page) *LoginAction {
	return &LoginAction{page: page}
}

func (a *LoginAction) CheckLoginStatus(ctx context.Context) (bool, error) {
	// 加超时保护：只是查登录态的快速检查，不应无限挂（登录扫码的等待在 Login/WaitForLogin 里）
	pp := a.page.Context(ctx).Timeout(30 * time.Second)
	pp.MustNavigate("https://www.xiaohongshu.com/explore").MustWaitLoad()

	time.Sleep(1 * time.Second)

	if CheckPageBlocked(pp) == xhserrors.ErrVerificationRequired {
		return false, xhserrors.ErrVerificationRequired
	}
	exists, _, err := pp.Has(`.main-container .user .link-wrapper .channel`)
	if err != nil {
		return false, errors.Wrap(err, "check login status failed")
	}

	if !exists {
		return false, errors.Wrap(err, "login status element not found")
	}

	return true, nil
}

// CurrentUser 当前登录用户的基础信息。
type CurrentUser struct {
	Nickname string `json:"nickname"`
	UserID   string `json:"userId"`
}

// CurrentUser 从当前页面的 __INITIAL_STATE__ 读取登录用户信息。
// 需在 CheckLoginStatus 之后调用：复用已加载的 explore 页，不做额外导航。
func (a *LoginAction) CurrentUser(ctx context.Context) (*CurrentUser, error) {
	pp := a.page.Context(ctx).Timeout(10 * time.Second)

	res, err := pp.Eval(`() => {
		const u = window.__INITIAL_STATE__ && window.__INITIAL_STATE__.user;
		const info = u && u.userInfo && u.userInfo.value !== undefined ? u.userInfo.value : (u && u.userInfo);
		if (!info || info.guest) return "";
		return JSON.stringify({nickname: info.nickname, userId: info.userId || info.user_id});
	}`)
	if err != nil {
		return nil, errors.Wrap(err, "read current user state failed")
	}

	raw := res.Value.String()
	if raw == "" {
		return nil, errors.New("current user not found in page state")
	}

	var user CurrentUser
	if err := json.Unmarshal([]byte(raw), &user); err != nil {
		return nil, errors.Wrap(err, "unmarshal current user failed")
	}

	return &user, nil
}

func (a *LoginAction) Login(ctx context.Context) error {
	pp := a.page.Context(ctx)

	// 导航到小红书首页，这会触发二维码弹窗
	pp.MustNavigate("https://www.xiaohongshu.com/explore").MustWaitLoad()

	time.Sleep(2 * time.Second)

	if exists, _, _ := pp.Has(".main-container .user .link-wrapper .channel"); exists {
		return nil
	}

	pp.MustElement(".main-container .user .link-wrapper .channel")

	return nil
}

func (a *LoginAction) FetchQrcodeImage(ctx context.Context) (string, bool, error) {
	pp := a.page.Context(ctx).Timeout(50 * time.Second)
	defer pp.CancelTimeout()
	pp.MustNavigate("https://www.xiaohongshu.com/explore").MustWaitLoad()

	// 不能把登录标志尚未渲染当成掉线。等到账号入口或可见的登录二维码出现。
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-pp.GetContext().Done():
			return "", false, pp.GetContext().Err()
		case <-ticker.C:
		}
		raw, err := mainFrameURL(pp)
		if err != nil {
			return "", false, err
		}
		u, err := url.Parse(raw)
		if err == nil && u.Scheme == "https" && u.Host == "www.rednote.com" {
			return "", false, ErrLoginRegionRedirect
		}
		if err != nil || u.Scheme != "https" || u.Host != "www.xiaohongshu.com" {
			return "", false, errors.New("无法确认登录页来源")
		}
		if classifyBlockedPath(u.EscapedPath()) == xhserrors.ErrVerificationRequired {
			return "", false, xhserrors.ErrVerificationRequired
		}
		if exists, _, err := pp.Has(".main-container .user .link-wrapper .channel"); err != nil {
			return "", false, err
		} else if exists {
			return "", true, nil
		}
		found, qr, err := pp.Has(".login-container .qrcode-img")
		if err != nil {
			return "", false, err
		}
		if !found {
			continue
		}
		if visible, err := qr.Visible(); err != nil || !visible {
			continue
		}
		src, err := qr.Attribute("src")
		if err != nil {
			return "", false, errors.Wrap(err, "读取登录二维码失败")
		}
		if src != nil && strings.HasPrefix(*src, "data:image/png;base64,") {
			return *src, false, nil
		}
	}
}

func (a *LoginAction) WaitForLogin(ctx context.Context) bool {
	pp := a.page.Context(ctx)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			el, err := pp.Element(".main-container .user .link-wrapper .channel")
			if err == nil && el != nil {
				return true
			}
		}
	}
}
