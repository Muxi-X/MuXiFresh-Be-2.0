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

func TestVerifyCaptchaLogicMapsRedisErrorToServerBusy(t *testing.T) {
	server := miniredis.RunT(t)
	cfg := config.Config{
		EmailCodeExpired: 10,
		CaptchaConf:      &config.CaptchaConf{},
	}
	svcCtx := &svc.ServiceContext{
		Config:      cfg,
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
	}
	code.Load(cfg, svcCtx)
	server.Close()

	l := NewVerifyCaptchaLogic(context.Background(), svcCtx)
	_, err := l.VerifyCaptcha(&types.VerifyCaptchaReq{ImageID: "img1", VerifyCode: "1234"})
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.SERVER_COMMON_ERROR {
		t.Fatalf("expected server busy CodeError, got %v", err)
	}
}
