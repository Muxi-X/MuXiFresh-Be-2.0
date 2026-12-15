// Package middleware 提供认证服务的请求限速中间件。
package middleware

import (
	"encoding/json"
	"net"
	"net/http"
	"path"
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
// 本中间件只做 IP 请求保护；发码接口的实际发送配额由业务层按邮箱统计。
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
		// 路由会 path.Clean，限速查表必须用同一路径，避免尾斜线/双斜线/.. 绕过规则。
		cleanPath := path.Clean(r.URL.Path)
		limiter, ok := rl.limiters[cleanPath]
		if !ok {
			next(w, r)
			return
		}
		state, err := limiter.TakeCtx(r.Context(), ClientIP(r))
		if err != nil {
			// Redis 不可用时 fail closed，避免限速失效期间被批量爆破。
			logx.WithContext(r.Context()).Errorf("rate limit check failed for %s: %v", cleanPath, err)
			writeTooManyRequests(w, cleanPath)
			return
		}
		if state == limit.OverQuota || state == limit.Unknown {
			writeTooManyRequests(w, cleanPath)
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
	if ip == nil || !isInternalIP(ip) {
		return host
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return host
	}
	parts := strings.Split(xff, ",")
	// 生产链路为 Caddy -> gateway -> userauth，gateway 会在 XFF 末尾追加一跳
	// 内网代理地址。只剥离这一跳并取右侧第一个合法地址，避免全内网链回退到
	// 最左侧被伪造值；非法片段不参与计算。
	last := strings.TrimSpace(parts[len(parts)-1])
	lastIP := net.ParseIP(last)
	if lastIP == nil || !isInternalIP(lastIP) {
		return host
	}
	for i := len(parts) - 2; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		parsed := net.ParseIP(candidate)
		if parsed == nil {
			continue
		}
		return parsed.String()
	}
	return host
}

func isInternalIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	// CGNAT 100.64.0.0/10 也可能出现在校园/运营商内网链路上。
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	return cgnat.Contains(ip)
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
