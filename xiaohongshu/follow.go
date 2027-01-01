package xiaohongshu

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/xpzouying/xiaohongshu-mcp/errors"
	"github.com/xpzouying/xiaohongshu-mcp/humanize"
)

type FollowResult struct {
	UserID    string `json:"user_id"`
	Nickname  string `json:"nickname"`
	Following bool   `json:"following"`
	Skipped   bool   `json:"skipped"`
	DryRun    bool   `json:"dry_run"`
}

// Follow 只做单向关注。按钮是切换开关，点击后即使未能确认也不能重试。
func (u *UserProfileAction) Follow(ctx context.Context, userID, xsecToken string, dryRun bool) (*FollowResult, error) {
	page := u.page.Context(ctx).Timeout(time.Minute)
	defer page.CancelTimeout()
	if err := page.Navigate(makeUserProfileURL(userID, xsecToken, TabNotes)); err != nil {
		return nil, fmt.Errorf("打开作者主页失败: %w", err)
	}
	if err := page.WaitStable(time.Second); err != nil {
		return nil, fmt.Errorf("等待作者主页加载失败: %w", err)
	}
	btn, following, err := readFollowButton(page, userID)
	if err != nil {
		return nil, err
	}
	names, err := page.Elements(".user-page .user-info .user-name")
	if err != nil || len(names) != 1 {
		return nil, fmt.Errorf("无法确认作者昵称")
	}
	name, err := names[0].Text()
	if err != nil || strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("读取作者昵称失败")
	}
	result := &FollowResult{
		UserID: userID, Nickname: strings.TrimSpace(name),
		Following: following, DryRun: dryRun, Skipped: dryRun || following,
	}
	if result.Skipped {
		return result, nil
	}

	if err := humanize.ClickChecked(btn); err != nil {
		return nil, fmt.Errorf("点击关注按钮失败，请先用 dry_run 核实状态: %w", err)
	}
	humanize.Delay(page.GetContext(), humanize.AfterInteract)
	_, following, err = readFollowButton(page, userID)
	if err != nil {
		return nil, fmt.Errorf("点击后未能确认关注状态，请用 dry_run 核实: %w", err)
	}
	if !following {
		return nil, fmt.Errorf("点击后未显示已关注，请用 dry_run 核实")
	}
	result.Following = true
	return result, nil
}

func checkFollowProfile(page *rod.Page, userID string) error {
	raw, err := mainFrameURL(page)
	if err != nil {
		return err
	}
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "https" || target.Host != "www.xiaohongshu.com" {
		return fmt.Errorf("未进入小红书作者主页")
	}
	if err := classifyBlockedPath(target.EscapedPath()); err != nil {
		return err
	}
	if strings.TrimSuffix(target.Path, "/") != "/user/profile/"+userID {
		return fmt.Errorf("当前主页与目标用户不符")
	}
	modal, _, err := page.Has(".login-modal.reds-modal-open, .xhs-login-modal.reds-modal-open")
	if err != nil {
		return err
	}
	if modal {
		return errors.ErrLoginRequired
	}
	// 游客也能看到关注按钮，需从导航栏确认当前账号。
	links, err := page.Elements(`.main-container .user a.link-wrapper[href], a.bottom-channel[href*="/user/profile/"]`)
	if err != nil {
		return err
	}
	for _, link := range links {
		if visible, err := link.Visible(); err != nil || !visible {
			continue
		}
		href, err := link.Property("href")
		if err != nil {
			continue
		}
		me, err := url.Parse(href.Str())
		if err != nil || me.Host != target.Host || !strings.HasPrefix(me.Path, "/user/profile/") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(me.Path, "/user/profile/"), "/")
		if id == "" || strings.Contains(id, "/") {
			continue
		}
		if id == userID {
			return fmt.Errorf("不能关注自己")
		}
		return nil
	}
	return errors.ErrLoginRequired
}

func readFollowButton(page *rod.Page, userID string) (*rod.Element, bool, error) {
	if err := checkFollowProfile(page, userID); err != nil {
		return nil, false, err
	}
	buttons, err := page.Elements(".user-page .user-info .info-right-area button.follow-button")
	if err != nil || len(buttons) != 1 {
		return nil, false, fmt.Errorf("未找到唯一的作者关注按钮")
	}
	btn := buttons[0]
	if visible, err := btn.Visible(); err != nil || !visible {
		return nil, false, fmt.Errorf("关注按钮不可见")
	}
	label, err := btn.Text()
	if err != nil {
		return nil, false, err
	}
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "已关注", "互相关注", "互关", "已互关", "following":
		return btn, true, nil
	case "关注", "回关", "follow", "follow back":
		if disabled, err := btn.Property("disabled"); err != nil || disabled.Bool() {
			return nil, false, fmt.Errorf("关注按钮不可用")
		}
		if aria, err := btn.Attribute("aria-disabled"); err != nil || (aria != nil && *aria == "true") {
			return nil, false, fmt.Errorf("关注按钮不可用")
		}
		return btn, false, nil
	default:
		return nil, false, fmt.Errorf("无法识别关注按钮状态")
	}
}
