package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

var testTrustedProxyCIDRs = []string{"10.0.0.0/8", "172.16.0.0/12"}

func newTestLimiter(t *testing.T) *RateLimiter {
	t.Helper()
	server := miniredis.RunT(t)
	rl, err := NewRateLimiter(redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}), testTrustedProxyCIDRs...)
	if err != nil {
		t.Fatalf("create rate limiter: %v", err)
	}
	return rl
}

func TestNewRateLimiterRequiresTrustedProxyCIDRs(t *testing.T) {
	if _, err := NewRateLimiter(nil); err == nil {
		t.Fatal("empty trusted proxy CIDR list must fail fast")
	}
	// 伪造默认内网 trusted 配置也不应被接受为显式配置以外的兜底。
	if _, err := NewRateLimiter(nil, "not-a-cidr"); err == nil {
		t.Fatal("invalid trusted proxy CIDR must fail fast")
	}
}

func TestRateLimiterBlocksOverQuotaPerIP(t *testing.T) {
	rl := newTestLimiter(t)
	nextCalls := 0
	handler := rl.Handle(func(w http.ResponseWriter, r *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusOK)
	})

	send := func(path, ip string) int {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.RemoteAddr = "10.0.0.2:4321"
		req.Header.Set("X-Forwarded-For", ip+", 172.18.0.2")
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec.Code
	}

	// register: 60 秒 5 次，第 6 次应被拒绝。
	for i := 0; i < 5; i++ {
		if code := send("/api/v2/auth/register", "198.51.100.1"); code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, code)
		}
	}
	if code := send("/api/v2/auth/register", "198.51.100.1"); code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after quota, got %d", code)
	}
	if nextCalls != 5 {
		t.Fatalf("downstream handler should run 5 times, got %d", nextCalls)
	}

	// 另一客户端 IP 不受影响。
	if code := send("/api/v2/auth/register", "198.51.100.2"); code != http.StatusOK {
		t.Fatalf("different IP should not be limited, got %d", code)
	}
}

func TestRateLimiterSkipsUnlistedPath(t *testing.T) {
	rl := newTestLimiter(t)
	handler := rl.Handle(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v2/auth/get-qntoken", nil)
	req.RemoteAddr = "198.51.100.3:1234"
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected unlisted path to pass, got %d", rec.Code)
	}
}

func TestRateLimiterIgnoresUntrustedXFF(t *testing.T) {
	rl := newTestLimiter(t)
	handler := rl.Handle(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// 直连对端是公网地址时，不应采信客户端伪造的 X-Forwarded-For。
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/register", nil)
		req.RemoteAddr = "203.0.113.50:1234"
		req.Header.Set("X-Forwarded-For", "198.51.100."+strconv.Itoa(i+1))
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/register", nil)
	req.RemoteAddr = "203.0.113.50:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.99")
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when spoofing XFF from public peer, got %d", rec.Code)
	}
}

func TestRateLimiterSendCodeUsesSeparateMessage(t *testing.T) {
	rl := newTestLimiter(t)
	handler := rl.Handle(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/send-verification-code", nil)
		req.RemoteAddr = "198.51.100.20:1234"
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	for i := 0; i < 60; i++ {
		if rec := send(); rec.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, rec.Code)
		}
	}
	rec := send()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	var body struct {
		Msg string `json:"msg"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Msg != "验证码请求过于频繁，请稍后重试" {
		t.Fatalf("unexpected 429 message: %q", body.Msg)
	}
}

func TestClientIPSkipsPrivateProxyHops(t *testing.T) {
	// Caddy 写入真实客户端 IP 后，gateway 追加 Caddy 容器内网地址。
	trusted, err := parseTrustedProxyCIDRs(testTrustedProxyCIDRs)
	if err != nil {
		t.Fatalf("parse cidrs: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	req.RemoteAddr = "172.18.0.3:4567"
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 172.18.0.2")
	if got := clientIP(req, trusted); got != "203.0.113.7" {
		t.Fatalf("expected client IP from Caddy chain, got %q", got)
	}
}

func TestClientIPHandlesAllInternalAndInvalidXFF(t *testing.T) {
	// 显式可信代理只含 Docker 网段时，内网客户端地址本身仍是客户端。
	trusted, err := parseTrustedProxyCIDRs([]string{"172.16.0.0/12"})
	if err != nil {
		t.Fatalf("parse cidrs: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	req.RemoteAddr = "172.18.0.3:4567"
	req.Header.Set("X-Forwarded-For", "198.51.100.99, 10.0.0.5, 172.18.0.2")
	if got := clientIP(req, trusted); got != "10.0.0.5" {
		t.Fatalf("expected rightmost non-proxy client IP, got %q", got)
	}

	// 非法 XFF 片段不能被当作限流 key。
	req.Header.Set("X-Forwarded-For", "not-an-ip, 172.18.0.2")
	if got := clientIP(req, trusted); got != "172.18.0.3" {
		t.Fatalf("invalid XFF should fall back to RemoteAddr, got %q", got)
	}
}

func TestRateLimiterNormalizesRequestPath(t *testing.T) {
	rl := newTestLimiter(t)
	handler := rl.Handle(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	paths := []struct{ path, ip string }{
		{"/api/v2/auth/register/", "198.51.100.30"},
		{"/api/v2/auth//register", "198.51.100.31"},
		{"/api/v2/auth/x/../register", "198.51.100.32"},
	}
	for _, tc := range paths {
		for i := 0; i < 5; i++ {
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			req.RemoteAddr = "10.0.0.2:4321"
			req.Header.Set("X-Forwarded-For", tc.ip+", 172.18.0.2")
			rec := httptest.NewRecorder()
			handler(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("path %q request %d: expected 200, got %d", tc.path, i+1, rec.Code)
			}
		}
		req := httptest.NewRequest(http.MethodPost, tc.path, nil)
		req.RemoteAddr = "10.0.0.2:4321"
		req.Header.Set("X-Forwarded-For", tc.ip+", 172.18.0.2")
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("path %q: expected normalized path to be rate limited, got %d", tc.path, rec.Code)
		}
	}
}

func TestRateLimiterRedisFailureReturns503(t *testing.T) {
	server := miniredis.RunT(t)
	rl, err := NewRateLimiter(redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}), testTrustedProxyCIDRs...)
	if err != nil {
		t.Fatalf("create rate limiter: %v", err)
	}
	handler := rl.Handle(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	server.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	req.RemoteAddr = "198.51.100.60:1234"
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on redis failure, got %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Msg string `json:"msg"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Msg != "服务繁忙，请稍后重试" {
		t.Fatalf("unexpected 503 message: %q", body.Msg)
	}
}

func TestExplicitTrustedProxyCIDRControlsXFF(t *testing.T) {
	rl, err := NewRateLimiter(nil, "172.18.0.0/16")
	if err != nil {
		t.Fatalf("create rate limiter: %v", err)
	}

	// 直连对端不属于显式可信代理网段时忽略 XFF，即便它是内网地址。
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.7, 172.18.0.2")
	if got := clientIP(req, rl.trustedProxies); got != "10.0.0.5" {
		t.Fatalf("expected untrusted peer to ignore XFF, got %q", got)
	}

	// 显式可信代理链会跳过所有可信跳，取首个非可信地址作为客户端 IP。
	req = httptest.NewRequest(http.MethodPost, "/api/v2/auth/login", nil)
	req.RemoteAddr = "172.18.0.3:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 172.18.0.2, 172.18.0.9")
	if got := clientIP(req, rl.trustedProxies); got != "203.0.113.7" {
		t.Fatalf("expected strict trusted chain to skip proxies, got %q", got)
	}
}
