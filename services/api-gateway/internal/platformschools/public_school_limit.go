package platformschools

import (
	"context"
	"net/http"
	"sync"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

const (
	publicSchoolReadWindow = time.Minute
	publicSchoolReadQuota  = 60
	publicSchoolMaxSources = 10000
)

// PublicSchoolReadLimiter 按可信来源预占一次公开查询额度。共享存储不可用时返回错误，由调用方处理降级。
type PublicSchoolReadLimiter interface {
	Allow(context.Context, string) (bool, error)
}

// LimitPublicSchoolRead 在查询学校前预占额度。只有允许降级时才使用独立的本进程内存桶。
func LimitPublicSchoolRead(next http.HandlerFunc, shared PublicSchoolReadLimiter, failClosed bool) http.Handler {
	type bucket struct {
		since time.Time
		count int
	}
	var mu sync.Mutex
	buckets := map[string]bucket{}
	cleanupAt := time.Now().Add(publicSchoolReadWindow)
	allowLocally := func(ip string, now time.Time) bool {
		mu.Lock()
		defer mu.Unlock()
		if !now.Before(cleanupAt) {
			for key, item := range buckets {
				if now.Sub(item.since) >= publicSchoolReadWindow {
					delete(buckets, key)
				}
			}
			cleanupAt = now.Add(publicSchoolReadWindow)
		}
		item, exists := buckets[ip]
		if !exists || now.Sub(item.since) >= publicSchoolReadWindow {
			item = bucket{since: now}
		}
		if item.count >= publicSchoolReadQuota || !exists && len(buckets) >= publicSchoolMaxSources {
			return false
		}
		item.count++
		buckets[ip] = item
		return true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 来源由可信代理中间件解析。绕过中间件的直接调用只使用 TCP 对端。
		ip := httpx.ClientIP(r)
		var allowed bool
		var err error
		if shared != nil {
			allowed, err = shared.Allow(r.Context(), ip)
		}
		if shared == nil || err != nil {
			if failClosed {
				httpx.Error(w, r, http.StatusServiceUnavailable, "school_lookup_limiter_unavailable", "school lookup rate limiter is temporarily unavailable")
				return
			}
			allowed = allowLocally(ip, time.Now())
		}
		if !allowed {
			w.Header().Set("Retry-After", "60")
			httpx.Error(w, r, http.StatusTooManyRequests, "school_lookup_rate_limited", "too many school name lookups; retry later")
			return
		}
		next(w, r)
	})
}
