package xiaohongshu

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"net/url"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/multi/qrcode/detector"
	"github.com/makiuchi-d/gozxing/qrcode/decoder"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
)

// 只从小红书自己的验证页取码。业务错误中的路径判断不能替代来源检查。
func verificationURL(page *rod.Page) string {
	raw, err := mainFrameURL(page)
	if err != nil {
		return ""
	}
	if !isVerificationURL(raw) {
		return ""
	}
	return raw
}

func isVerificationURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil &&
		(u.Host == "www.xiaohongshu.com" || u.Host == creatorHost) &&
		classifyBlockedPath(u.EscapedPath()) == xhserrors.ErrVerificationRequired
}

// 验证码可能在 canvas 或跨域 iframe 中。只保留唯一可识别的二维码，不发送页面截图。
func verificationPNG(data []byte) string {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return ""
	}
	matrix, err := bitmap.GetBlackMatrix()
	if err != nil {
		return ""
	}
	codes, err := detector.NewMultiDetector(matrix).DetectMulti(nil)
	if err != nil || len(codes) != 1 {
		return ""
	}
	bits := codes[0].GetBits()
	const scale = 6
	size := (bits.GetWidth() + 8) * scale
	out, err := gozxing.NewBitMatrix(size, size)
	if err != nil {
		return ""
	}
	for y := 0; y < bits.GetHeight(); y++ {
		for x := 0; x < bits.GetWidth(); x++ {
			if bits.Get(x, y) {
				if err := out.SetRegion((x+4)*scale, (y+4)*scale, scale, scale); err != nil {
					return ""
				}
			}
		}
	}
	// 解码器会原地修改矩阵，必须在拷贝之后校验。码的内容不写入日志。
	if _, err := decoder.NewDecoder().DecodeWithoutHint(bits); err != nil {
		return ""
	}
	var buf bytes.Buffer
	if png.Encode(&buf, out) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func FetchVerificationCode(ctx context.Context, page *rod.Page) (string, error) {
	page = page.Context(ctx)
	target := verificationURL(page)
	if target == "" {
		return "", errors.New("无法确认安全验证页来源")
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
		if verificationURL(page) != target {
			return "", errors.New("安全验证页已变化")
		}
		data, err := page.Screenshot(false, nil)
		if err != nil {
			continue
		}
		if src := verificationPNG(data); src != "" && verificationURL(page) == target {
			return src, nil
		}
	}
}

// 离开验证页也可能只是登录失效或跳转失败，需在站内连续确认已恢复的页面。
func WaitForVerification(ctx context.Context, page *rod.Page) bool {
	page = page.Context(ctx)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var previous string
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
		raw, err := mainFrameURL(page)
		if err == nil && verifiedPage(page, raw) {
			if raw == previous {
				return true
			}
			previous = raw
		} else {
			previous = ""
		}
	}
}

func verifiedPage(page *rod.Page, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || classifyBlockedPath(u.EscapedPath()) != nil {
		return false
	}
	var selector string
	switch u.Host {
	case "www.xiaohongshu.com":
		selector = `.main-container .user .link-wrapper .channel, a.bottom-channel[href*="/user/profile/"]`
		if strings.TrimSuffix(u.EscapedPath(), "/") == "/search_result" {
			selector += ", section.note-item a.cover, .feeds-container .note-item"
		}
	case creatorHost:
		if strings.HasPrefix(u.EscapedPath(), "/login") {
			return false
		}
		if ok, _ := creatorPublishRoute(raw); ok {
			return hasCreatorUploadPanel(page)
		}
		selector = ".user-info, .creator-header .avatar"
	default:
		return false
	}
	if modal, _, err := page.Has(".login-container .qrcode-img, .login-modal.reds-modal-open, .xhs-login-modal.reds-modal-open"); err != nil || modal {
		return false
	}
	ok, _, err := page.Has(selector)
	return err == nil && ok
}
