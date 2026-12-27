package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/gateway/internal/config"
)

func TestSetForwardsToUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-Path", r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("up"))
	}))
	defer upstream.Close()

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	set, err := NewSet([]config.Upstream{{Name: "auth", Host: u.Hostname(), Port: port}})
	if err != nil {
		t.Fatalf("NewSet() = %v, want nil", err)
	}

	p, ok := set.Get("auth")
	if !ok {
		t.Fatal("Get(auth) = not found, want proxy")
	}
	if _, ok := set.Get("missing"); ok {
		t.Fatal("Get(missing) = found, want not found")
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://example.com/api/v2/auth/login?x=1", nil)
	p.ServeHTTP(rec, req)

	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTeapot)
	}
	if rec.Body.String() != "up" {
		t.Fatalf("body = %q, want %q", rec.Body.String(), "up")
	}
	if got := rec.Header().Get("X-Seen-Path"); got != "/api/v2/auth/login" {
		t.Fatalf("upstream path = %q, want %q", got, "/api/v2/auth/login")
	}
}

func TestProxyReturnsBadGatewayWhenUpstreamDown(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	upstream.Close()

	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	set, err := NewSet([]config.Upstream{{Name: "auth", Host: u.Hostname(), Port: port}})
	if err != nil {
		t.Fatalf("NewSet() = %v, want nil", err)
	}

	p, ok := set.Get("auth")
	if !ok {
		t.Fatal("Get(auth) = not found, want proxy")
	}

	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.com/api/v2/auth/login", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
}

func TestResponseHeaderTimeout(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(u.Port())
	set, err := newSet([]config.Upstream{{Name: "slow", Host: u.Hostname(), Port: port}}, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := set.Get("slow")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		p.ServeHTTP(w, httptest.NewRequest("GET", "/", nil).WithContext(ctx))
		close(done)
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("upstream never received request")
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("proxy did not return before request deadline")
	}
	if w.Code != http.StatusBadGateway || ctx.Err() != nil {
		t.Fatal(w.Code, ctx.Err())
	}
}
