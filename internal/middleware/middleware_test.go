package middleware

// B9：登录限流器必须回收完全空闲的 IP 状态，且不能把退避中的 IP 清掉。

import (
	"fmt"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestLoginLimiterSweepsIdleIPs(t *testing.T) {
	l := NewLoginLimiter(5)
	now := time.Now()
	// 100 个完全空闲的 IP：令牌桶满、无失败、无退避。
	for i := 0; i < 100; i++ {
		l.perIP[fmt.Sprintf("10.0.0.%d", i)] = &ipState{
			lim: rate.NewLimiter(rate.Every(time.Minute), 5),
		}
	}
	// 一个正在退避的 IP：绝不能被清掉。
	l.perIP["10.9.9.9"] = &ipState{
		lim:     rate.NewLimiter(rate.Every(time.Minute), 5),
		fails:   10,
		backoff: time.Minute,
		until:   now.Add(time.Minute),
	}
	l.lastSweep = now.Add(-2 * time.Minute)

	if ok, _ := l.Allow("192.168.1.1"); !ok {
		t.Fatalf("新 IP 首次登录应放行")
	}
	l.mu.Lock()
	_, kept := l.perIP["10.9.9.9"]
	n := len(l.perIP)
	l.mu.Unlock()
	if !kept {
		t.Fatalf("退避中的 IP 被错误清理")
	}
	if n != 2 { // 退避 IP + 新请求 IP
		t.Fatalf("清理后条目 = %d，期望 2（空闲 IP 应被回收）", n)
	}

	// 退避到期且计数归零 → 下一次清理可回收。
	l.mu.Lock()
	st := l.perIP["10.9.9.9"]
	st.fails, st.backoff, st.until = 0, 0, time.Time{}
	st.lim = rate.NewLimiter(rate.Every(time.Minute), 5)
	l.lastSweep = time.Now().Add(-2 * time.Minute)
	l.mu.Unlock()
	if ok, _ := l.Allow("192.168.1.2"); !ok {
		t.Fatalf("另一个新 IP 应放行")
	}
	l.mu.Lock()
	_, still := l.perIP["10.9.9.9"]
	l.mu.Unlock()
	if still {
		t.Fatalf("退避结束后的空闲 IP 未被回收")
	}
}
