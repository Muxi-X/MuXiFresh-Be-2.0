package tool

import (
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

	if !ccnuLoginWithBase(server.URL, "20240001", "p&ss=w#d") {
		t.Fatal("expected login success")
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

	if ccnuLoginWithBase(server.URL, "20240001", "wrong") {
		t.Fatal("expected login failure")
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

	if ccnuLoginWithBase(server.URL, "20240001", "wrong") {
		t.Fatal("expected login failure without ticket")
	}
}
