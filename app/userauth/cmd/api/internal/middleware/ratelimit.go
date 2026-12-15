// Package middleware 提供认证服务的请求限速中间件。
package middleware

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"github.com/zeromicro/go-zero/core/limit"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

type rule struct {
	period int
	quota  int
}

// 认证与发码接口按 IP 做请求保护；窗口与配额为保守默认值，防止邮箱轰炸、
// 在线撞库以及把 ccnuLogin 当成学校 CAS 的密码验证 oracle。
// 发码接口只限制请求频率（共享出口按峰值留量），实际发送配额在业务校验后按邮箱单独计数。
var defaultRules = map[string]rule{
	"/api/v2/auth/login":                  {period: 60, quota: 10},
	"/api/v2/auth/register":               {period: 60, quota: 5},
	"/api/v2/auth/auth-set-password":      {period: 60, quota: 10},
	"/api/v2/auth/send-verification-code": {period: 600, quota: 60},
	"/api/v2/auth/ccnuLogin":              {period: 60, quota: 5},
	"/api/v2/auth/set-student-id":         {period: 60, quota: 5},
	"/api/v2/auth/email":                  {period: 60, quota: 10},
	"/api/v2/auth/set-password":           {period: 60, quota: 10},
	"/api/v2/auth/verify-captcha":         {period: 60, quota: 20},
	"/api/v2/auth/get-captcha":            {period: 60, quota: 20},
}

// RateLimiter 基于 Redis 固定窗口计数做分布式限速。
type RateLimiter struct {
	limiters map[string]*limit.PeriodLimit
}

func NewRateLimiter(redisClient *redis.Redis) *RateLimiter {
	limiters := make(map[string]*limit.PeriodLimit, len(defaultRules))
	for path, r := range defaultRules {
		limiters[path] = limit.NewPeriodLimit(r.period, r.quota, redisClient, "ratelimit:userauth:"+path+":")
	}
	return &RateLimiter{limiters: limiters}
}

func (rl *RateLimiter) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limiter, ok := rl.limiters[r.URL.Path]
		if !ok {
			next(w, r)
			return
		}
		state, err := limiter.TakeCtx(r.Context(), ClientIP(r))
		if err != nil {
			// Redis 不可用时 fail closed，避免限速失效期间被批量爆破。
			logx.WithContext(r.Context()).Errorf("rate limit check failed for %s: %v", r.URL.Path, err)
			writeTooManyRequests(w, r.URL.Path)
			return
		}
		if state == limit.OverQuota || state == limit.Unknown {
			writeTooManyRequests(w, r.URL.Path)
			return
		}
		next(w, r)
	}
}

// ClientIP 解析真实客户端 IP。生产链路为 Caddy -> gateway -> userauth：
// Caddy 写入客户端 IP，gateway 的 ReverseProxy 又会追加一跳内网代理地址，
// 因此不能简单取最右侧（会得到 Caddy 容器 IP，所有用户共享同一个桶）。
// 只有在直连对端是内网/本机代理时才采信 XFF，并从右向左跳过内网代理跳，
// 取第一个非内网地址；若全为内网则回退最左侧。没有可信代理头时用 RemoteAddr。
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || host == "" {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil || !(ip.IsLoopback() || ip.IsPrivate()) {
		return host
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return host
	}
	parts := strings.Split(xff, ",")
	var leftmost string
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		if candidate == "" {
			continue
		}
		leftmost = candidate
		parsed := net.ParseIP(candidate)
		if parsed != nil && (parsed.IsLoopback() || parsed.IsPrivate()) {
			continue
		}
		return candidate
	}
	if leftmost != "" {
		return leftmost
	}
	return host
}

func writeTooManyRequests(w http.ResponseWriter, path string) {
	msg := "请求过于频繁，请稍后重试"
	if path == "/api/v2/auth/send-verification-code" {
		msg = "验证码请求过于频繁，请稍后重试"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"code": -1,
		"msg":  msg,
	})
}
