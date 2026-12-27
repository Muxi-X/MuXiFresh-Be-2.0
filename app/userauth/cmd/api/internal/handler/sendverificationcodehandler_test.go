package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
)

func TestSendVerificationCodeHandlerCaptchaFieldsOptionalAtParse(t *testing.T) {
	handler := SendVerificationCodeHandler(&svc.ServiceContext{
		Config: config.Config{EnforceSendCodeCaptcha: true},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/send-verification-code",
		strings.NewReader(`{"email":"user@example.com","type":"register"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler(rec, req)

	var body struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v body=%s", err, rec.Body.String())
	}
	if !strings.Contains(body.Msg, "图形验证码错误或已失效") {
		t.Fatalf("missing captcha should be rejected by business check when enforced, body=%s", rec.Body.String())
	}
}
