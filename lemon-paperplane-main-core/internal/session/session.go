// Package session 判断本进程所在的登录会话还在不在。
//
// macOS 上脱离出来的内核（PPID 1）在用户注销、重新登录后不会被结束，但它所在的 launchd 引导命名空间已经没了。
// 它和它起的所有程序都连不上系统服务，最明显的是系统域名解析（getaddrinfo、ping、curl、Go 的 cgo 解析）
// 立即报「no such host」；dig 直接问 DNS 服务器还是好的，所以很像网络或代理的问题。
// 这时 `launchctl managername` 报「Could not get manager name.」并以非 0 退出；
// 会话正常时它输出 Aqua（图形界面）、Background（SSH 等）或 System（launchd 系统域）。
// 其他系统没有这个问题，一律视为不知道（nil）。
package session

import (
	"context"
	"sync"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

// Probe 现查一次本进程的登录会话。known=false：这个系统不支持，或这次没查成（命令没跑起来、超时），不下结论。
func Probe() (st model.LoginSession, known bool) { return probeFn() }

var probeFn = probe

// maxAge：Current 复用上次结果的时长。system.info 很频繁，不必每次都起一个进程。
const maxAge = 10 * time.Second

// Monitor 缓存会话状态，并在会话结束时通知内核。
type Monitor struct {
	mu        sync.Mutex
	st        *model.LoginSession
	checkedAt time.Time
}

func NewMonitor() *Monitor { return &Monitor{} }

// Current 返回会话状态；超过 maxAge 就重新查。不支持的系统返回 nil。
func (m *Monitor) Current() *model.LoginSession {
	m.mu.Lock()
	if m.st != nil && time.Since(m.checkedAt) < maxAge {
		st := *m.st
		m.mu.Unlock()
		return &st
	}
	m.mu.Unlock()
	st, known := probeFn()
	return m.record(st, known)
}

func (m *Monitor) record(st model.LoginSession, known bool) *model.LoginSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	if known {
		m.st, m.checkedAt = &st, time.Now()
	}
	if m.st == nil {
		return nil
	}
	cur := *m.st
	return &cur
}

// Watch 每隔 interval 查一次；会话原本好好的、之后连续两次查到已结束，就调用一次 onEnded 并返回。
// 一开始就不在活的会话里（从已结束的会话里拉起的）不算「结束」：调用方自己看 Current 决定怎么提示，不在这里反复退出。
// 不支持的系统直接返回。
func (m *Monitor) Watch(ctx context.Context, interval time.Duration, onEnded func()) {
	if !supported {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	wasAlive, dead := false, 0
	for {
		st, known := probeFn()
		m.record(st, known)
		switch {
		case !known:
			// 这次没查成，不改判断
		case st.Alive:
			wasAlive, dead = true, 0
		case wasAlive:
			dead++
			if dead >= 2 {
				onEnded()
				return
			}
		default:
			return // 从一开始就不在活的会话里
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
