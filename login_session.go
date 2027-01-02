package main

import (
	"os"
	"sync"
)

// loginSessions 管理「已发出二维码、还在等扫码」的登录会话。
//
// 取一次二维码就要留一个浏览器活着等扫码，否则检测不到登录、也存不了 cookie。
// 但没有任何东西拦着重复调用，于是每调一次就多一个浏览器活到超时为止。
// 这里的约束是：同一时刻只保留一个待扫码会话，开新的就把旧的关掉。
type loginSessions struct {
	mu                   sync.Mutex
	seq                  uint64
	cancel               func()
	verificationNotified os.FileInfo
}

// 自动提醒不得抢占用户正在扫描的会话。同一份 Cookie 只由定时检查提醒一次。
func (l *loginSessions) tryStart(cancel func(), periodicVerification os.FileInfo) (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil || sameSession(periodicVerification, l.verificationNotified) {
		return 0, false
	}
	l.seq++
	l.cancel = cancel
	return l.seq, true
}

func (l *loginSessions) markVerificationSent(seq uint64, info os.FileInfo) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seq == seq {
		l.verificationNotified = info
	}
}

// start 结束上一个待扫码会话（如果有），登记新的，返回本次会话的序号。
// 序号用于 finish 判断自己是不是仍然是当前会话。
func (l *loginSessions) start(cancel func()) uint64 {
	l.mu.Lock()
	prev := l.cancel
	l.seq++
	seq := l.seq
	l.cancel = cancel
	l.mu.Unlock()

	// 放到锁外调用：取消动作会触发对方 goroutine 的收尾，避免相互等待
	if prev != nil {
		prev()
	}
	return seq
}

// finish 会话自己结束时清理登记。仅当它仍是当前会话才清，
// 否则会把后来者的登记抹掉，导致后来者永远不会被 start 关闭。
func (l *loginSessions) finish(seq uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.seq == seq {
		l.cancel = nil
	}
}

func (l *loginSessions) active() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cancel != nil
}

// 取消与扫码成功可能同时发生，旧会话不得覆盖新登录或撤销用户的重置。
func (l *loginSessions) saveIfCurrent(seq uint64, save func() error) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seq != seq || l.cancel == nil {
		return false, nil
	}
	return true, save()
}

func (l *loginSessions) reset() {
	l.mu.Lock()
	cancel := l.cancel
	l.cancel = nil
	l.verificationNotified = nil
	l.seq++
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
