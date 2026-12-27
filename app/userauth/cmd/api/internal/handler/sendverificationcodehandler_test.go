package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
)

func TestSendVerificationCodeHandlerRequiresCaptchaFields(t *testing.T) {
	handler := SendVerificationCodeHandler(&svc.ServiceContext{})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/send-verification-code",
		strings.NewReader(`{"email":"user@example.com","type":"register"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code == http.StatusOK {
		t.Fatalf("missing captcha fields must be rejected at parse time, body=%s", rec.Body.String())
	}
}
