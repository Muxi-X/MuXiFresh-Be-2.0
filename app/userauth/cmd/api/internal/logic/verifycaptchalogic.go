package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type VerifyCaptchaLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewVerifyCaptchaLogic(ctx context.Context, svcCtx *svc.ServiceContext) *VerifyCaptchaLogic {
	return &VerifyCaptchaLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *VerifyCaptchaLogic) VerifyCaptcha(req *types.VerifyCaptchaReq) (resp *types.VerifyCaptchaResp, err error) {
	match, err := code.NewCaptcha().VerifyCaptchaWithError(req.ImageID, req.VerifyCode)
	if err != nil {
		l.Errorf("verify captcha failed: %v", err)
		return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "验证服务繁忙，请稍后重试")
	}
	if !match {
		return nil, xerr.NewErrCodeMsg(xerr.VERIFY_CODE_ERROR, "图形验证码错误或已失效")
	}
	return &types.VerifyCaptchaResp{
		Flag: true,
	}, nil
}
