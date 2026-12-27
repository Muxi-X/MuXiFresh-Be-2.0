// Package middleware 提供认证服务的请求限速中间件。
package middleware

import (
	"encoding/json"
	"errors"
	"fmt"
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
// 本中间件只做 IP 请求保护；#95 会在业务层额外按邮箱统计实际发送配额。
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

// defaultTrustedProxyCIDRs 仅在未显式配置可信代理时使用，保持既有 Caddy -> gateway
// -> userauth 内网链路兼容；生产应通过 TrustedProxyCIDRs 收窄到实际代理网段。
var defaultTrustedProxyCIDRs = []string{
	"127.0.0.0/8", "::1/128",
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
	"100.64.0.0/10", "169.254.0.0/16", "fe80::/10", "fc00::/7",
}

// RateLimiter 基于 Redis 固定窗口计数做分布式限速。
type RateLimiter struct {
	limiters map[string]*limit.PeriodLimit
	// trustedProxies 是显式配置的可信代理网段；strictTrusted 表示配置过显式网段，
	// 此时从右向左跳过所有可信代理跳，首个非可信地址才是客户端 IP。
	trustedProxies []*net.IPNet
	strictTrusted  bool
}

func NewRateLimiter(redisClient *redis.Redis, trustedProxyCIDRs ...string) (*RateLimiter, error) {
	strict := len(trustedProxyCIDRs) > 0
	cidrs := defaultTrustedProxyCIDRs
	if strict {
		cidrs = trustedProxyCIDRs
	}
	trusted, err := parseTrustedProxyCIDRs(cidrs)
	if err != nil {
		return nil, err
	}

	limiters := make(map[string]*limit.PeriodLimit, len(defaultRules))
	for path, r := range defaultRules {
		limiters[path] = limit.NewPeriodLimit(r.period, r.quota, redisClient, "ratelimit:userauth:"+path+":")
	}
	return &RateLimiter{
		limiters:       limiters,
		trustedProxies: trusted,
		strictTrusted:  strict,
	}, nil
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
		state, err := limiter.TakeCtx(r.Context(), clientIP(r, rl.trustedProxies, rl.strictTrusted))
		if err != nil {
			// Redis 不可用时 fail closed，返回 503 便于监控区分基础设施故障与真实超限。
			logx.WithContext(r.Context()).Errorf("rate limit check failed for %s: %v", cleanPath, err)
			writeServiceUnavailable(w)
			return
		}
		if state == limit.Unknown {
			logx.WithContext(r.Context()).Errorf("rate limit returned unknown state for %s", cleanPath)
			writeServiceUnavailable(w)
			return
		}
		if state == limit.OverQuota {
			writeTooManyRequests(w, cleanPath)
			return
		}
		next(w, r)
	}
}

// ClientIP 解析真实客户端 IP。生产链路为 Caddy -> gateway -> userauth：
// Caddy 写入客户端 IP，gateway 的 ReverseProxy 又会追加一跳代理地址。
// 仅在直连对端属于可信代理时采信 XFF；显式配置可信代理网段时跳过所有可信跳，
// 未配置时保留原先"只剥离末尾一跳"的兼容行为；非法片段跳过，无可用地址时回落 RemoteAddr。
func ClientIP(r *http.Request) string {
	return clientIP(r, mustParseTrustedProxyCIDRs(defaultTrustedProxyCIDRs), false)
}

func clientIP(r *http.Request, trusted []*net.IPNet, strict bool) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || host == "" {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil || !containsIP(trusted, ip) {
		return host
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return host
	}
	parts := strings.Split(xff, ",")
	if strict {
		for i := len(parts) - 1; i >= 0; i-- {
			parsed := net.ParseIP(strings.TrimSpace(parts[i]))
			if parsed == nil || containsIP(trusted, parsed) {
				continue
			}
			return parsed.String()
		}
		return host
	}

	// 兼容默认路径：末尾一跳应为可信代理，跳过它后取右侧第一个合法地址；
	// 非法片段不参与计算，避免回退到最左侧可伪造值。
	last := net.ParseIP(strings.TrimSpace(parts[len(parts)-1]))
	if last == nil || !containsIP(trusted, last) {
		return host
	}
	for i := len(parts) - 2; i >= 0; i-- {
		parsed := net.ParseIP(strings.TrimSpace(parts[i]))
		if parsed == nil {
			continue
		}
		return parsed.String()
	}
	return host
}

func parseTrustedProxyCIDRs(entries []string) ([]*net.IPNet, error) {
	nets := make([]*net.IPNet, 0, len(entries))
	for _, entry := range entries {
		for _, raw := range strings.Split(entry, ",") {
			cidr := strings.TrimSpace(raw)
			if cidr == "" {
				continue
			}
			if ip := net.ParseIP(cidr); ip != nil {
				bits := 128
				if ip.To4() != nil {
					ip = ip.To4()
					bits = 32
				}
				nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
				continue
			}
			_, network, err := net.ParseCIDR(cidr)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q: %w", cidr, err)
			}
			nets = append(nets, network)
		}
	}
	if len(nets) == 0 {
		return nil, errors.New("trusted proxy CIDR list is empty")
	}
	return nets, nil
}

func mustParseTrustedProxyCIDRs(entries []string) []*net.IPNet {
	nets, err := parseTrustedProxyCIDRs(entries)
	if err != nil {
		panic(err)
	}
	return nets
}

func containsIP(nets []*net.IPNet, ip net.IP) bool {
	for _, network := range nets {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func writeTooManyRequests(w http.ResponseWriter, path string) {
	msg := "请求过于频繁，请稍后重试"
	if path == "/api/v2/auth/send-verification-code" {
		msg = "验证码请求过于频繁，请稍后重试"
	}
	writeJSONError(w, http.StatusTooManyRequests, msg)
}

func writeServiceUnavailable(w http.ResponseWriter) {
	writeJSONError(w, http.StatusServiceUnavailable, "服务繁忙，请稍后重试")
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"code": -1,
		"msg":  msg,
	})
}
