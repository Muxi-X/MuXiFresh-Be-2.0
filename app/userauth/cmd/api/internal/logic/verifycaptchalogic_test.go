package logic

import (
	"context"
	"errors"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/xerr"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestVerifyCaptchaLogicMismatchAndStorageError(t *testing.T) {
	server := miniredis.RunT(t)
	cfg := config.Config{
		EmailCodeExpired: 10,
		CaptchaConf:      &config.CaptchaConf{},
	}
	svcCtx := &svc.ServiceContext{
		Config:      cfg,
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
	}
	code.Load(cfg, svcCtx.RedisClient)
	t.Cleanup(code.CloseEmailRedis)
	if err := svcCtx.RedisClient.Setex("fresh:captcha:img1", "1234", 60); err != nil {
		t.Fatalf("set captcha: %v", err)
	}

	l := NewVerifyCaptchaLogic(context.Background(), svcCtx)
	_, err := l.VerifyCaptcha(&types.VerifyCaptchaReq{ImageID: "img1", VerifyCode: "0000"})
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.VERIFY_CODE_ERROR {
		t.Fatalf("expected VERIFY_CODE_ERROR, got %v", err)
	}
	if codeErr.GetErrMsg() != "图形验证码错误或已失效" {
		t.Fatalf("unexpected mismatch message: %q", codeErr.GetErrMsg())
	}

	// 同一 Captcha 单例在 Redis 关闭后必须返回服务繁忙，而不是验证码错误。
	server.Close()
	_, err = l.VerifyCaptcha(&types.VerifyCaptchaReq{ImageID: "img1", VerifyCode: "1234"})
	codeErr = nil
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.SERVER_COMMON_ERROR {
		t.Fatalf("expected server busy CodeError, got %v", err)
	}
	if codeErr.GetErrMsg() != "验证服务繁忙，请稍后重试" {
		t.Fatalf("unexpected server busy message: %q", codeErr.GetErrMsg())
	}
}
