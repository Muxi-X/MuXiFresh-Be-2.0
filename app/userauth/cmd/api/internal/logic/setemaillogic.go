package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"context"
	"errors"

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

// Overridable seams so the failure/restore path stays testable without Redis.
var (
	verifySetEmailCode  = code.ConsumeEmailCode
	restoreSetEmailCode = code.RestoreEmailCode
)

func (l *SetEmailLogic) SetEmail(req *types.SetEmailReq) (resp *types.SetEmailResp, err error) {

	email, err := tool.ValidateEmail(req.Email)
	if err != nil {
		return nil, err
	}
	receipt := verifySetEmailCode(globalKey.SetEmail, email, req.VerifyCode)
	if receipt == "" {
		return nil, errors.New("verify code failed")
	}
	SetEmailResp, err := l.svcCtx.AccountCenterClient.SetEmail(l.ctx, &accountcenterclient.SetEmailReq{
		Email:  email,
		UserId: ctxData.GetUserIdFromCtx(l.ctx),
	})
	if err != nil {
		l.restoreCode(email, req.VerifyCode, receipt)
		return nil, err
	}

	return &types.SetEmailResp{
		Flag: SetEmailResp.Flag,
	}, nil
}

// restoreCode puts the consumed code back when the follow-up step failed, so a
// retry with the same code still works.
func (l *SetEmailLogic) restoreCode(email, verifyCode, receipt string) {
	if err := restoreSetEmailCode(globalKey.SetEmail, email, verifyCode, receipt); err != nil {
		l.Errorf("restore set-email code for %s failed: %v", email, err)
	}
}
