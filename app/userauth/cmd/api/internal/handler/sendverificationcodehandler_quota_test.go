package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/mailer"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestSendVerificationCodeHandlerQuotaReturns429(t *testing.T) {
	server := miniredis.RunT(t)
	cfg := config.Config{
		EmailCodeExpired:       10,
		CaptchaConf:            &config.CaptchaConf{},
		EnforceSendCodeCaptcha: true,
	}
	queue := mailer.NewWithSender(10, 2, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	t.Cleanup(queue.Close)
	svcCtx := &svc.ServiceContext{
		Config:      cfg,
		Mailer:      queue,
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
	}
	code.Load(cfg, svcCtx.RedisClient)
	t.Cleanup(func() { queue.Close(); code.CloseEmailRedis() })
	handler := SendVerificationCodeHandler(svcCtx)

	do := func() *httptest.ResponseRecorder {
		if err := svcCtx.RedisClient.Setex("fresh:captcha:img1", "1234", 60); err != nil {
			t.Fatalf("set captcha: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/send-verification-code",
			strings.NewReader(`{"email":"quota-handler@example.com","type":"register","image_id":"img1","verify_code":"1234"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	for i := 0; i < code.SendCodeQuota; i++ {
		if rec := do(); rec.Code != http.StatusOK {
			t.Fatalf("send %d: expected 200, got %d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := do()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after quota, got %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Code != -1 || body.Msg != "验证码发送过于频繁，请稍后重试" {
		t.Fatalf("unexpected 429 body: %+v", body)
	}
}
