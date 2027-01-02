package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/go-rod/rod"
	"github.com/sirupsen/logrus"
	"github.com/xpzouying/xiaohongshu-mcp/cookies"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

func (s *XiaohongshuService) sessionInfo() os.FileInfo {
	if s.monitor == nil || s.monitor.sendVerification == nil {
		return nil
	}
	info, _ := os.Stat(cookies.GetCookiesFilePath())
	return info
}

// 验证只在触发它的浏览器中有效。关闭前检查主框架，也覆盖未显式返回风控错误的操作。
func (s *XiaohongshuService) openPage() (*rod.Page, func()) {
	info := s.sessionInfo()
	b := newBrowser()
	var page *rod.Page
	defer func() {
		if page == nil {
			b.Close()
		}
	}()
	page = b.NewPage()
	return page, func() {
		if info != nil && errors.Is(xiaohongshu.CheckPageBlocked(page), xhserrors.ErrVerificationRequired) && s.startVerification(page, b.Close, info, false) {
			return
		}
		b.Close()
	}
}

func (s *XiaohongshuService) startVerification(page *rod.Page, closeBrowser func(), info os.FileInfo, periodic bool) bool {
	if info == nil || !sameSession(s.sessionInfo(), info) {
		return false
	}
	var periodicSession os.FileInfo
	if periodic {
		periodicSession = info
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	seq, ok := s.logins.tryStart(cancel, periodicSession)
	if !ok {
		cancel()
		return false
	}
	go func() {
		defer func() {
			if recover() != nil {
				logrus.Warnf("安全验证浏览器异常，会话 #%d", seq)
			}
		}()
		defer closeBrowser()
		defer cancel()
		defer s.logins.finish(seq)

		if ok, err := hasLoginSession(cookies.GetCookiesFilePath()); err != nil || !ok {
			return
		}
		fetchCtx, stop := context.WithTimeout(ctx, 15*time.Second)
		src, err := xiaohongshu.FetchVerificationCode(fetchCtx, page)
		stop()
		if err != nil {
			if ctx.Err() == nil {
				logrus.Warnf("未取得可用的安全验证二维码，会话 #%d", seq)
			}
			return
		}
		if ctx.Err() != nil || !sameSession(s.sessionInfo(), info) {
			return
		}
		deadline, _ := ctx.Deadline()
		if err := s.monitor.sendVerification(ctx, src, deadline); err != nil {
			logrus.Warnf("安全验证邮件发送失败，会话 #%d", seq)
			return
		}
		s.logins.markVerificationSent(seq, info)
		logrus.Infof("已发送安全验证邮件，等待扫码，会话 #%d", seq)
		if !xiaohongshu.WaitForVerification(ctx, page) {
			logrus.Infof("安全验证等待结束，未保存会话 #%d", seq)
			return
		}
		saved, err := s.saveScan(ctx, seq, page, info)
		if err != nil {
			logrus.Warnf("安全验证后未能保存会话 #%d", seq)
		} else if saved {
			logrus.Infof("安全验证通过，已保存会话 #%d", seq)
		}
	}()
	return true
}
