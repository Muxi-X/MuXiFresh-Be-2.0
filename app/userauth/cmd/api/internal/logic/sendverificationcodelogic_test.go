package logic

import (
	"context"
	"errors"
	"testing"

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
	t.Helper()

	server := miniredis.RunT(t)
	cfg := config.Config{
		EmailCodeExpired: 10,
		CaptchaConf:      &config.CaptchaConf{},
	}
	svcCtx := &svc.ServiceContext{
		Config:      cfg,
		Mailer:      queue,
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
	}
	// code.Load 注入的是包级 Redis 客户端，同一进程内后续用例会复用最新值。
	code.Load(cfg, svcCtx)

	return NewSendVerificationCodeLogic(context.Background(), svcCtx), server
}

func TestSendVerificationCodeRollsBackWhenQueueClosed(t *testing.T) {
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, code string) error { return nil })
	queue.Close()

	logic, server := newSendVerificationCodeLogic(t, queue)

	_, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email: "user@example.com",
		Type:  globalKey.Register,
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
}

func TestSendVerificationCodeKeepsCodeWhenEnqueued(t *testing.T) {
	// 注入空发送器，避免用例触发真实 SMTP 与重试退避。
	queue := mailer.NewWithSender(1, 1, func(mailbox, typ, code string) error { return nil })
	t.Cleanup(queue.Close)

	logic, server := newSendVerificationCodeLogic(t, queue)

	if _, err := logic.SendVerificationCode(&types.SendEmailCodeReq{
		Email: "user@example.com",
		Type:  globalKey.Register,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !server.Exists(globalKey.Register + "user@example.com") {
		t.Fatal("verification code must stay after a successful enqueue")
	}
}
