package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type SetPasswordLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetPasswordLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetPasswordLogic {
	return &SetPasswordLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *SetPasswordLogic) SetPassword(req *types.SetPasswordReq) (resp *types.SetPasswordResp, err error) {

	if tool.PasswordTooLong(req.Password) {
		return nil, xerr.NewErrCodeMsg(xerr.REUQEST_PARAM_ERROR, "密码长度不能超过72字节")
	}
	email := tool.NormalizeEmail(ctxData.GetEmailFromCtx(l.ctx))
	legacySetPassword := func() (*accountcenterclient.SetPasswordResp, error) {
		// 旧 SetPassword 只接受 MD5 摘要，降级时必须先本地哈希，不能发送明文。
		return l.svcCtx.AccountCenterClient.SetPassword(l.ctx, &accountcenterclient.SetPasswordReq{
			Email:    email,
			Password: tool.EncryptedPasswordMD5(req.Password),
		})
	}
	var setPasswordResp *accountcenterclient.SetPasswordResp
	if legacyRPCModeActive("setpassword") {
		setPasswordResp, err = legacySetPassword()
	} else {
		setPasswordResp, err = l.svcCtx.AccountCenterClient.SetPasswordV2(l.ctx, &accountcenterclient.SetPasswordReq{
			Email:    email,
			Password: req.Password,
		})
		if status.Code(err) == codes.Unimplemented {
			markLegacyRPCMode("setpassword")
			setPasswordResp, err = legacySetPassword()
		}
	}
	if err != nil {
		return nil, err
	}
	return &types.SetPasswordResp{Flag: setPasswordResp.Flag}, nil
}
