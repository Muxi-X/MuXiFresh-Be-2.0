// Package proxy builds one reverse proxy per configured upstream.
package proxy

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"time"

	"MuXiFresh-Be-2.0/app/gateway/internal/config"
)

// Set holds one reverse proxy per upstream name.
type Set struct {
	proxies map[string]*httputil.ReverseProxy
}

// NewSet builds a reverse proxy for each upstream. The proxies rewrite only
// scheme and host, so method, path, query, body and headers reach the upstream
// unchanged.
func NewSet(upstreams []config.Upstream) (*Set, error) {
	return newSet(upstreams, 30*time.Second)
}

func newSet(upstreams []config.Upstream, timeout time.Duration) (*Set, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// 透明代理不设总超时，ResponseHeaderTimeout 仅约束等待上游响应头阶段；
	// 响应体阶段由客户端断开或上游主动关闭释放连接。
	transport.ResponseHeaderTimeout = timeout
	transport.MaxIdleConns = 256
	transport.MaxIdleConnsPerHost = 32
	transport.IdleConnTimeout = 90 * time.Second
	set := &Set{proxies: make(map[string]*httputil.ReverseProxy, len(upstreams))}
	for _, upstream := range upstreams {
		target, err := url.Parse("http://" + net.JoinHostPort(upstream.Host, strconv.Itoa(upstream.Port)))
		if err != nil {
			return nil, fmt.Errorf("upstream %q: %w", upstream.Name, err)
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.Transport = transport
		set.proxies[upstream.Name] = proxy
	}
	return set, nil
}

// Get returns the reverse proxy for the given upstream name.
func (s *Set) Get(name string) (*httputil.ReverseProxy, bool) {
	p, ok := s.proxies[name]
	return p, ok
}
