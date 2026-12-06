package session

import (
	"context"
	"testing"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

type result struct {
	alive, known bool
}

// fake 依次返回给定结果，用完后一直返回最后一个。
func fake(t *testing.T, seq ...result) {
	t.Helper()
	oldProbe, oldSupported := probeFn, supported
	t.Cleanup(func() { probeFn, supported = oldProbe, oldSupported })
	supported = true
	i := 0
	probeFn = func() (model.LoginSession, bool) {
		r := seq[len(seq)-1]
		if i < len(seq) {
			r = seq[i]
		}
		i++
		m := ""
		if r.alive {
			m = "Aqua"
		}
		return model.LoginSession{Manager: m, Alive: r.alive}, r.known
	}
}

func watch(t *testing.T) (ended bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		NewMonitor().Watch(ctx, time.Millisecond, func() { ended = true })
		close(done)
	}()
	<-done
	return ended
}

var (
	alive   = result{alive: true, known: true}
	dead    = result{alive: false, known: true}
	unknown = result{}
)

func TestWatchEndsAfterTwoDeadChecks(t *testing.T) {
	fake(t, alive, alive, dead, dead)
	if !watch(t) {
		t.Fatal("会话结束后没有通知")
	}
}

func TestWatchIgnoresSingleDeadCheck(t *testing.T) {
	// 一次查到结束、下一次又好了（比如那一刻起进程失败）：不算结束，之后一直正常直到超时
	fake(t, alive, dead, alive, unknown, alive)
	if watch(t) {
		t.Fatal("偶发一次失败就当成会话结束了")
	}
}

func TestWatchIgnoresUnknownBetweenDeadChecks(t *testing.T) {
	fake(t, alive, dead, unknown, dead)
	if !watch(t) {
		t.Fatal("中间一次没查成，不该打断判断")
	}
}

func TestWatchDoesNotEndWhenStartedDead(t *testing.T) {
	// 从已结束的会话里拉起的内核：不反复退出，交给客户端看 Current 换新
	fake(t, dead)
	if watch(t) {
		t.Fatal("一开始就不在活的会话里，不该当成「结束」")
	}
}

func TestWatchKeepsGoingWhenFirstCheckUnknown(t *testing.T) {
	fake(t, unknown, alive, dead, dead)
	if !watch(t) {
		t.Fatal("第一次没查成后应继续查")
	}
}

func TestCurrentCachesAndKeepsLastKnown(t *testing.T) {
	fake(t, alive, unknown)
	m := NewMonitor()
	if st := m.Current(); st == nil || !st.Alive || st.Manager != "Aqua" {
		t.Fatalf("第一次：%+v", st)
	}
	m.checkedAt = time.Now().Add(-time.Hour) // 让缓存过期，下一次查不成
	if st := m.Current(); st == nil || !st.Alive {
		t.Fatalf("没查成时应保留上次结果：%+v", st)
	}
}

func TestCurrentNilWhenNeverKnown(t *testing.T) {
	fake(t, unknown)
	if st := NewMonitor().Current(); st != nil {
		t.Fatalf("不知道时应返回 nil：%+v", st)
	}
}
