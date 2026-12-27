package tool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

const ccnuLoginTestPage = `<html><body id="cas">` +
	`<script src="/cas/js/cas.js;jsessionid=SESSION123"></script>` +
	`<div class="logo"><input name="username"/><input name="lt" value="LT-12345"/></div>` +
	`</body></html>`

func TestCCNULoginEncodesFormAndChecksTicket(t *testing.T) {
	var received url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(ccnuLoginTestPage))
			return
		}
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse form: %v", err)
			}
			received = r.PostForm
			w.Header().Set("Location", "https://one.ccnu.edu.cn/cas/login_portal?ticket=ST-1")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer server.Close()

	ok, err := ccnuLoginWithBase(context.Background(), server.URL, "20240001", "p&ss=w#d")
	if err != nil || !ok {
		t.Fatalf("expected login success, ok=%v err=%v", ok, err)
	}
	if received.Get("username") != "20240001" || received.Get("password") != "p&ss=w#d" || received.Get("lt") != "LT-12345" {
		t.Fatalf("unexpected form values: %v", received)
	}
	if received.Get("submit") != "登录" {
		t.Fatalf("unexpected submit: %q", received.Get("submit"))
	}
}

func TestCCNULoginRejectsPageWithoutTicket(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(ccnuLoginTestPage))
			return
		}
		// 登录失败页也会下发 cookie，但不会 302 到带 ticket 的 service。
		http.SetCookie(w, &http.Cookie{Name: "CASTGC", Value: "TGT-invalid"})
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ok, err := ccnuLoginWithBase(context.Background(), server.URL, "20240001", "wrong")
	if err != nil || ok {
		t.Fatalf("expected credential rejection without infra error, ok=%v err=%v", ok, err)
	}
}

func TestCCNULoginRejectsRedirectWithoutTicket(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(ccnuLoginTestPage))
			return
		}
		w.Header().Set("Location", "https://one.ccnu.edu.cn/cas/login_portal")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()

	ok, err := ccnuLoginWithBase(context.Background(), server.URL, "20240001", "wrong")
	if err != nil || ok {
		t.Fatalf("expected login failure without ticket, ok=%v err=%v", ok, err)
	}
}

func TestCCNULoginRejectsInvalidTicketRedirectTargets(t *testing.T) {
	locations := []string{
		"http://one.ccnu.edu.cn/cas/login_portal?ticket=ST-1",
		"https://one.ccnu.edu.cn:8443/cas/login_portal?ticket=ST-1",
		"https://one.ccnu.edu.cn/cas/other?ticket=ST-1",
		"https://evil.example/cas/login_portal?ticket=ST-1",
	}
	for _, location := range locations {
		t.Run(location, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					_, _ = w.Write([]byte(ccnuLoginTestPage))
					return
				}
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
			}))
			defer server.Close()
			ok, err := ccnuLoginWithBase(context.Background(), server.URL, "20240001", "pw")
			if err != nil || ok {
				t.Fatalf("invalid target must be rejected without infra error, ok=%v err=%v", ok, err)
			}
		})
	}
}

func TestCCNULoginReturnsErrorOnUpstreamFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(ccnuLoginTestPage))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	serverURL := server.URL
	server.Close()

	if ok, err := ccnuLoginWithBase(context.Background(), serverURL, "20240001", "pw"); err == nil || ok {
		t.Fatalf("network failure must return error, ok=%v err=%v", ok, err)
	}
}

func TestCCNULoginReturnsErrorOnServerFailureStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(ccnuLoginTestPage))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	if ok, err := ccnuLoginWithBase(context.Background(), server.URL, "20240001", "pw"); err == nil || ok {
		t.Fatalf("5xx must return error, ok=%v err=%v", ok, err)
	}
}

func TestCCNULoginReturnsErrorOnTruncatedPostBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(ccnuLoginTestPage))
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("hijacker not supported")
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatalf("hijack: %v", err)
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer server.Close()
	if ok, err := ccnuLoginWithBase(context.Background(), server.URL, "20240001", "pw"); err == nil || ok {
		t.Fatalf("truncated response body must return error, ok=%v err=%v", ok, err)
	}
}
