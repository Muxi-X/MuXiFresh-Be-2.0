package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"google.golang.org/grpc/status"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type SetEmailLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetEmailLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetEmailLogic {
	return &SetEmailLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *SetEmailLogic) SetEmail(req *types.SetEmailReq) (resp *types.SetEmailResp, err error) {

	email, err := tool.ValidateEmail(req.Email)
	if err != nil {
		return nil, err
	}
	userID := ctxData.GetUserIdFromCtx(l.ctx)
	if _, err := primitive.ObjectIDFromHex(userID); err != nil {
		return nil, xerr.NewErrCodeMsg(xerr.REUQEST_PARAM_ERROR, "非法的用户身份")
	}
	if err := consumeVerificationCode(globalKey.SetEmail, email, req.VerifyCode); err != nil {
		return nil, err
	}
	SetEmailResp, err := l.svcCtx.AccountCenterClient.SetEmail(l.ctx, &accountcenterclient.SetEmailReq{
		Email:  email,
		UserId: userID,
	})
	if err != nil {
		if status.Convert(err).Message() == "邮箱已被占用" {
			return nil, err
		}
		l.Errorf("set email RPC failed: %s", status.Code(err))
		return nil, xerr.NewErrMsg("操作结果未确认，请检查当前绑定邮箱，必要时重新获取验证码")
	}

	return &types.SetEmailResp{
		Flag: SetEmailResp.Flag,
	}, nil
}
