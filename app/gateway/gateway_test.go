package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/gateway/internal/config"
)

func startUpstream(t *testing.T, name string) (*httptest.Server, config.Upstream) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(name))
	}))

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	return srv, config.Upstream{Name: name, Host: u.Hostname(), Port: port}
}

func TestGatewayRoutesEveryPrefixToItsUpstream(t *testing.T) {
	names := []string{"auth", "user", "task", "review", "form", "schedule"}
	upstreams := make([]config.Upstream, 0, len(names))
	for _, name := range names {
		srv, u := startUpstream(t, name)
		defer srv.Close()
		upstreams = append(upstreams, u)
	}

	var c config.Config
	c.Name = "gateway-test"
	c.Host = "127.0.0.1"
	c.Upstreams = upstreams

	server, err := buildServer(c)
	if err != nil {
		t.Fatalf("buildServer() = %v, want nil", err)
	}
	defer server.Stop()

	tests := []struct {
		path string
		want string
	}{
		{path: "/api/v2/auth/login", want: "auth"},
		{path: "/api/v2/users/info/1", want: "user"},
		{path: "/api/v2/task/assigned/list", want: "task"},
		{path: "/api/v2/review/export", want: "review"},
		{path: "/api/v2/form/view", want: "form"},
		{path: "/api/v2/recruit/deadline", want: "form"},
		{path: "/api/v2/schedule/create", want: "schedule"},
	}

	for _, tt := range tests {
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
		if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
			t.Errorf("%s -> (%d, %q), want (200, %q)", tt.path, rec.Code, rec.Body.String(), tt.want)
		}
	}
}

func TestBuildServerFailsFastOnUnknownUpstream(t *testing.T) {
	var c config.Config
	c.Name = "gateway-test"
	c.Upstreams = []config.Upstream{{Name: "auth", Host: "127.0.0.1", Port: 1}}

	if _, err := buildServer(c); err == nil {
		t.Fatal("buildServer() with missing upstreams = nil, want error")
	}
}

// Pin the existing go-zero middleware behavior, not a security guarantee:
// MaxBytes checks ContentLength, not bytes consumed from a streaming body.
// A stronger body limit needs a deliberate gateway contract change.
func TestGatewayMaxBytesChecksOnlyDeclaredLength(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(strconv.FormatInt(n, 10)))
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
	var c config.Config
	c.Name = "gateway-maxbytes-test"
	c.Host = "127.0.0.1"
	c.MaxBytes = 4
	for _, name := range []string{"auth", "user", "task", "review", "form", "schedule"} {
		c.Upstreams = append(c.Upstreams, config.Upstream{Name: name, Host: u.Hostname(), Port: port})
	}
	c.ApplyInfra()
	server, err := buildServer(c)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()

	const path = "/api/v2/auth/test"
	const oversized = "12345"
	t.Run("declared oversize", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(oversized))
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("declared oversize status = %d, want 413", rec.Code)
		}
	})
	t.Run("unknown length body", func(t *testing.T) {
		// Unlike strings.Reader, this wrapper does not let httptest infer
		// ContentLength, so the request is forwarded as a streaming body.
		req := httptest.NewRequest(http.MethodPost, path, io.NopCloser(strings.NewReader(oversized)))
		if req.ContentLength != -1 {
			t.Fatalf("fixture ContentLength = %d, want -1", req.ContentLength)
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "5" {
			t.Fatalf("unknown-length body status = %d, upstream bytes = %q, want 200/5", rec.Code, rec.Body.String())
		}
	})
}
