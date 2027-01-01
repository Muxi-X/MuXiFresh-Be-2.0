package logic

import (
	"context"
	"errors"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/mailer"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/xerr"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func newSendVerificationCodeLogic(t *testing.T, queue *mailer.Mailer) (*SendVerificationCodeLogic, *miniredis.Miniredis) {
	return newSendVerificationCodeLogicWithEnforce(t, queue, true)
}

func newSendVerificationCodeLogicWithEnforce(t *testing.T, queue *mailer.Mailer, enforce bool) (*SendVerificationCodeLogic, *miniredis.Miniredis) {
	t.Helper()

	server := miniredis.RunT(t)
	cfg := config.Config{
		EmailCodeExpired:       10,
		CaptchaConf:            &config.CaptchaConf{},
		EnforceSendCodeCaptcha: enforce,
	}
	svcCtx := &svc.ServiceContext{
		Config:      cfg,
		Mailer:      queue,
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
	}
	// code.Load 注入的是包级 Redis 客户端，同一进程内后续用例会复用最新值。
	code.Load(cfg, svcCtx.RedisClient)
	t.Cleanup(func() { queue.Close(); code.CloseEmailRedis() })

	prevVerify := verifyCaptcha
	verifyCaptcha = func(id, answer string) (bool, error) { return true, nil }
	t.Cleanup(func() { verifyCaptcha = prevVerify })

	return NewSendVerificationCodeLogic(context.Background(), svcCtx), server
}

func TestSendVerificationCodeRevokesButChargesWhenQueueClosed(t *testing.T) {
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	queue.Close()

	logic, server := newSendVerificationCodeLogic(t, queue)

	_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email:      "user@example.com",
		Type:       globalKey.Register,
		ImageID:    "img1",
		VerifyCode: "1234",
	})
	if err == nil {
		t.Fatal("expected an error when the queue is closed")
	}

	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) {
		t.Fatalf("expected a CodeError for the client, got %T: %v", err, err)
	}
	// 固定文案，确保队列实现细节不会直接泄露给前端。
	const wantMsg = "邮件发送繁忙，请稍后重试"
	if codeErr.GetErrMsg() != wantMsg {
		t.Fatalf("unexpected client-facing message: %q", codeErr.GetErrMsg())
	}

	if server.Exists(globalKey.Register + "user@example.com") {
		t.Fatal("verification code must be rolled back when it cannot be enqueued")
	}
	quotaKey := code.SendCodeQuotaPrefix + "user@example.com"
	if n, err := server.ZMembers(quotaKey); err != nil || len(n) != 1 {
		t.Fatalf("failed enqueue must retain exactly one admitted attempt: %d %v", len(n), err)
	}
	if server.Exists("emailgen:" + globalKey.Register + "user@example.com") {
		t.Fatal("unqueued generation must be removed")
	}
	for i := 1; i < code.SendCodeQuota; i++ {
		_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
			Email: "user@example.com", Type: globalKey.Register, ImageID: "img1", VerifyCode: "1234",
		})
		if !errors.As(err, &codeErr) || codeErr.GetErrMsg() != wantMsg {
			t.Fatalf("attempt %d unexpected error: %v", i, err)
		}
	}
	_, err = logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email: "user@example.com", Type: globalKey.Register, ImageID: "img1", VerifyCode: "1234",
	})
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.TOO_MANY_REQUESTS_ERROR {
		t.Fatalf("failed attempts must exhaust quota: %v", err)
	}

}

func TestSendVerificationCodeQuotaCountsOnlySuccessfulValidation(t *testing.T) {
	queue := mailer.NewWithSender(10, 2, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	t.Cleanup(queue.Close)

	logic, _ := newSendVerificationCodeLogic(t, queue)

	// 非法邮箱在参数校验阶段失败，不应占用实际发码配额。
	if _, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email: "not-an-email",
		Type:  globalKey.Register,
	}); err == nil {
		t.Fatal("expected invalid email error")
	}

	for i := 0; i < code.SendCodeQuota; i++ {
		if _, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
			Email:      "quota@example.com",
			Type:       globalKey.Register,
			ImageID:    "img1",
			VerifyCode: "1234",
		}); err != nil {
			t.Fatalf("send %d should succeed, got: %v", i+1, err)
		}
	}

	_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email:      "quota@example.com",
		Type:       globalKey.Register,
		ImageID:    "img1",
		VerifyCode: "1234",
	})
	if err == nil {
		t.Fatal("expected send code quota error")
	}
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) {
		t.Fatalf("expected CodeError, got %T: %v", err, err)
	}
	if codeErr.GetErrMsg() != "验证码发送过于频繁，请稍后重试" {
		t.Fatalf("unexpected quota message: %q", codeErr.GetErrMsg())
	}
	if codeErr.GetErrCode() != xerr.TOO_MANY_REQUESTS_ERROR {
		t.Fatalf("unexpected quota code: %d", codeErr.GetErrCode())
	}

	// 配额按邮箱统计，其他邮箱不受影响。
	if _, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email:      "other@example.com",
		Type:       globalKey.Register,
		ImageID:    "img1",
		VerifyCode: "1234",
	}); err != nil {
		t.Fatalf("other email should not share quota, got: %v", err)
	}
}

func TestSendVerificationCodeBadCaptchaDoesNotConsumeQuota(t *testing.T) {
	queue := mailer.NewWithSender(10, 2, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	t.Cleanup(queue.Close)

	logic, _ := newSendVerificationCodeLogic(t, queue)
	verifyCaptcha = func(id, answer string) (bool, error) { return answer == "1234", nil }

	// 填错图形验证码不进入实际发码配额。
	for i := 0; i < code.SendCodeQuota+1; i++ {
		_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
			Email:      "captcha@example.com",
			Type:       globalKey.Register,
			ImageID:    "img1",
			VerifyCode: "wrong",
		})
		if err == nil {
			t.Fatalf("attempt %d: expected captcha error", i+1)
		}
	}

	// 之前的错误尝试没有扣减额度，正确验证码仍可正常发码。
	if _, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email:      "captcha@example.com",
		Type:       globalKey.Register,
		ImageID:    "img1",
		VerifyCode: "1234",
	}); err != nil {
		t.Fatalf("valid captcha should still be allowed, got: %v", err)
	}
}

func TestSendVerificationCodeKeepsCodeWhenEnqueued(t *testing.T) {
	// 注入空发送器，避免用例触发真实 SMTP 与重试退避；顺带断言有效期来自配置。
	gotExpire := make(chan int, 1)
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, code string, expireMinutes int) error {
		gotExpire <- expireMinutes
		return nil
	})
	t.Cleanup(queue.Close)

	logic, server := newSendVerificationCodeLogic(t, queue)

	if _, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email:      "user@example.com",
		Type:       globalKey.Register,
		ImageID:    "img1",
		VerifyCode: "1234",
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !server.Exists(globalKey.Register + "user@example.com") {
		t.Fatal("verification code must stay after a successful enqueue")
	}

	select {
	case expire := <-gotExpire:
		if expire != 10 { // 测试配置里的 EmailCodeExpired
			t.Fatalf("mail must carry the configured TTL, got %d minutes", expire)
		}
	case <-time.After(time.Second):
		t.Fatal("message was not delivered")
	}
}

func TestSendVerificationCodeRejectsBadCaptcha(t *testing.T) {
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	t.Cleanup(queue.Close)

	logic, server := newSendVerificationCodeLogic(t, queue)
	verifyCaptcha = func(id, answer string) (bool, error) { return false, nil }

	_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email:      "user@example.com",
		Type:       globalKey.Register,
		ImageID:    "img1",
		VerifyCode: "wrong",
	})
	if err == nil {
		t.Fatal("expected bad captcha to be rejected")
	}
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.VERIFY_CODE_ERROR {
		t.Fatalf("expected VERIFY_CODE_ERROR, got %v", err)
	}
	if server.Exists(globalKey.Register + "user@example.com") {
		t.Fatal("verification code must not be stored when captcha fails")
	}
}

func TestSendVerificationCodeRejectsEmptyCaptcha(t *testing.T) {
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	t.Cleanup(queue.Close)

	logic, server := newSendVerificationCodeLogic(t, queue)
	// 即使底层验证函数误判为 true，空字段也必须在逻辑层被拦下。
	verifyCaptcha = func(id, answer string) (bool, error) { return true, nil }

	_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email: "user@example.com",
		Type:  globalKey.Register,
	})
	if err == nil {
		t.Fatal("expected empty captcha fields to be rejected")
	}
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.VERIFY_CODE_ERROR {
		t.Fatalf("expected VERIFY_CODE_ERROR, got %v", err)
	}
	if server.Exists(globalKey.Register + "user@example.com") {
		t.Fatal("verification code must not be stored when captcha is empty")
	}
}

func TestSendVerificationCodeCaptchaSingleFieldAndStoreError(t *testing.T) {
	queue := mailer.NewWithSender(10, 2, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	t.Cleanup(queue.Close)

	logic, server := newSendVerificationCodeLogic(t, queue)
	verifyCaptcha = func(id, answer string) (bool, error) { return true, nil }

	for _, req := range []*types.SendEmailCodeReq{
		{Email: "user@example.com", Type: globalKey.Register, VerifyCode: "1234"},
		{Email: "user@example.com", Type: globalKey.Register, ImageID: "img1"},
	} {
		_, err := logic.SendVerificationCode(req)
		var codeErr *xerr.CodeError
		if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.VERIFY_CODE_ERROR {
			t.Fatalf("missing single captcha field must return VERIFY_CODE_ERROR, got %v", err)
		}
	}

	// 图形验证码存储/Redis 异常应归类为服务繁忙，而不是验证码错误。
	verifyCaptcha = func(id, answer string) (bool, error) { return false, errors.New("redis down") }
	_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email: "user@example.com", Type: globalKey.Register, ImageID: "img1", VerifyCode: "1234",
	})
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.SERVER_COMMON_ERROR || codeErr.GetErrMsg() != "验证服务繁忙，请稍后重试" {
		t.Fatalf("captcha store error must map to server busy, got %v", err)
	}
	if server.Exists(globalKey.Register + "user@example.com") {
		t.Fatal("verification code must not be stored when captcha store fails")
	}
}

func TestSendVerificationCodeSkipsCaptchaWhenNotEnforced(t *testing.T) {
	queue := mailer.NewWithSender(10, 2, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	t.Cleanup(queue.Close)

	logic, server := newSendVerificationCodeLogicWithEnforce(t, queue, false)
	verifyCaptcha = func(id, answer string) (bool, error) {
		t.Fatal("captcha must not be verified when enforcement is disabled")
		return false, nil
	}
	if _, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email: "legacy@example.com",
		Type:  globalKey.Register,
	}); err != nil {
		t.Fatalf("legacy request without captcha should succeed when disabled, got %v", err)
	}
	if !server.Exists(globalKey.Register + "legacy@example.com") {
		t.Fatal("verification code should be stored for legacy request")
	}
}

func TestSendVerificationCodeQueueFullRevokesOnlyRejectedCode(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, value string, expireMinutes int) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return nil
	})
	l, server := newSendVerificationCodeLogic(t, queue)
	t.Cleanup(func() { close(release) })
	send := func(email string) error {
		_, err := l.SendVerificationCode(&types.SendEmailCodeReq{Email: email, Type: globalKey.Register, ImageID: "img1", VerifyCode: "1234"})
		return err
	}
	if err := send("running@example.com"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	if err := send("queued@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := send("rejected@example.com"); err == nil {
		t.Fatal("expected full queue")
	}
	for _, email := range []string{"running@example.com", "queued@example.com"} {
		if !server.Exists(globalKey.Register + email) {
			t.Fatalf("unrelated admitted code was revoked: %s", email)
		}
	}
	if server.Exists(globalKey.Register+"rejected@example.com") || server.Exists("emailgen:"+globalKey.Register+"rejected@example.com") {
		t.Fatal("rejected code remained active")
	}
	if members, err := server.ZMembers(code.SendCodeQuotaPrefix + "rejected@example.com"); err != nil || len(members) != 1 {
		t.Fatalf("attempt not charged: %v %v", members, err)
	}
}

func TestSendVerificationCodeInvalidPurposeDoesNotCharge(t *testing.T) {
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, value string, expireMinutes int) error { return nil })
	l, server := newSendVerificationCodeLogic(t, queue)
	_, err := l.SendVerificationCode(&types.SendEmailCodeReq{Email: "user@example.com", Type: "invalid", ImageID: "img1", VerifyCode: "1234"})
	if err == nil || server.Exists(code.SendCodeQuotaPrefix+"user@example.com") {
		t.Fatalf("invalid purpose charged quota: %v", err)
	}
}

// Fault injection after a successful quota reservation: Redis rejects SETEX
// with a zero TTL. Production config validation never permits this value.
func TestSendVerificationCodeStoreFailureRetainsAttempt(t *testing.T) {
	sent := make(chan struct{}, 1)
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, value string, expireMinutes int) error {
		sent <- struct{}{}
		return nil
	})
	l, server := newSendVerificationCodeLogic(t, queue)
	before := code.EmailCodeExpired
	code.EmailCodeExpired = 0
	t.Cleanup(func() { code.EmailCodeExpired = before })
	const email = "store-failure@example.com"
	_, err := l.SendVerificationCode(&types.SendEmailCodeReq{Email: email, Type: globalKey.Register, ImageID: "img1", VerifyCode: "1234"})
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrMsg() != "服务繁忙，请稍后重试" {
		t.Fatalf("store failure: %v", err)
	}
	if members, err := server.ZMembers(code.SendCodeQuotaPrefix + email); err != nil || len(members) != 1 {
		t.Fatalf("admitted write failure must be charged: %v %v", members, err)
	}
	if server.Exists(globalKey.Register+email) || server.Exists("emailgen:"+globalKey.Register+email) {
		t.Fatal("failed SETEX left a valid code")
	}
	queue.Close()
	select {
	case <-sent:
		t.Fatal("write failure enqueued a message")
	default:
	}
}
