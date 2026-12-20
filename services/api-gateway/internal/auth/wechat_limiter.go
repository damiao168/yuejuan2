package auth

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"github.com/redis/go-redis/v9"
)

const (
	wechatEntryChallenge = "challenge"
	wechatEntryCallback  = "callback"
	wechatEntryPoll      = "poll"
	wechatEntryWindow    = time.Minute
)

// WechatEntryLimiter 按服务端解析的来源 IP 限制匿名入口。允许请求也计数，不清除密码失败历史。
type WechatEntryLimiter interface {
	Allow(context.Context, string, string, time.Time) WechatEntryDecision
}

// WechatEntryDecision 保留本次预占结果；Degraded 与配额是否放行分别判断。
type WechatEntryDecision struct {
	RetryAfter time.Duration
	Allowed    bool
	// 本次预占的依赖状态不能被其他请求或就绪探测恢复后的全局健康位覆盖。
	Degraded bool
}

type wechatEntryLimiter struct {
	entries  map[string]loginReservationLimiter
	degraded func() bool
	probe    func(context.Context) error
}

// 轮询每 1.8 秒一次。1200 次允许约 36 个浏览器共用学校出口，不与二维码创建额度混用。
func newWechatEntryLimiter(makeLimiter func(int) loginReservationLimiter) *wechatEntryLimiter {
	return &wechatEntryLimiter{entries: map[string]loginReservationLimiter{
		wechatEntryChallenge: makeLimiter(15),
		wechatEntryCallback:  makeLimiter(120),
		wechatEntryPoll:      makeLimiter(1200),
	}}
}

func NewMemoryWechatEntryLimiter() WechatEntryLimiter {
	return newWechatEntryLimiter(func(limit int) loginReservationLimiter {
		return NewLoginFailureLimiter(limit, wechatEntryWindow)
	})
}

func NewRedisWechatEntryLimiter(client redis.UniversalClient) WechatEntryLimiter {
	var limiters []*redisWechatEntryWindow
	guard := newWechatEntryLimiter(func(limit int) loginReservationLimiter {
		limiter := &redisWechatEntryWindow{RedisLoginFailureLimiter: NewRedisLoginFailureLimiter(client, limit, wechatEntryWindow)}
		limiters = append(limiters, limiter)
		return limiter
	})
	guard.degraded = func() bool {
		for _, limiter := range limiters {
			if limiter.health.degraded.Load() {
				return true
			}
		}
		return false
	}
	guard.probe = func(ctx context.Context) error {
		err := probeRedisWechatEntryWindow(ctx, client)
		for _, limiter := range limiters {
			if err != nil {
				limiter.markDegraded()
			} else {
				limiter.markHealthy()
			}
		}
		return err
	}
	return guard
}

func (l *wechatEntryLimiter) Allow(ctx context.Context, entry, source string, now time.Time) WechatEntryDecision {
	limiter := l.entries[entry]
	if limiter == nil {
		return WechatEntryDecision{RetryAfter: wechatEntryWindow}
	}
	// 不使用账号、密码或轮询凭据作为桶键；不同入口及密码登录不能互相清空、占用额度。
	key := "wechat-entry|" + entry + "|" + normalizeLoginSource(source)
	receipt, retry, blocked := limiter.Reserve(ctx, key, now)
	return WechatEntryDecision{RetryAfter: retry, Allowed: !blocked, Degraded: receipt.fallback}
}

func (l *wechatEntryLimiter) Degraded() bool {
	return l != nil && l.degraded != nil && l.degraded()
}

func (l *wechatEntryLimiter) Probe(ctx context.Context) error {
	if l != nil && l.probe != nil {
		return l.probe(ctx)
	}
	return nil
}

func (h *Handler) allowWechatEntry(w http.ResponseWriter, r *http.Request, entry string, callback bool) bool {
	decision := h.wechatLimiter.Allow(r.Context(), entry, h.remoteIP(r), time.Now().UTC())
	degraded := decision.Degraded
	if status, ok := h.wechatLimiter.(LoginLimiterStatus); ok {
		degraded = degraded || status.Degraded()
	}
	if h.loginLimiterFailClosed && degraded {
		if callback {
			h.wechatCallbackPage(w, http.StatusServiceUnavailable, "微信登录暂不可用", "请稍后重试，或返回电脑端使用账号密码登录。")
		} else {
			httpx.Error(w, r, http.StatusServiceUnavailable, "auth_rate_limiter_unavailable", "authentication rate limiter is temporarily unavailable")
		}
		return false
	}
	if decision.Allowed {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((decision.RetryAfter+time.Second-1)/time.Second))))
	if callback {
		h.wechatCallbackPage(w, http.StatusTooManyRequests, "请求过于频繁", "请稍后返回电脑端重新扫码。")
	} else {
		httpx.Error(w, r, http.StatusTooManyRequests, "wechat_rate_limited", "too many wechat login requests; retry later")
	}
	return false
}
