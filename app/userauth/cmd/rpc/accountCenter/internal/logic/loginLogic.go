package logic

import (
	"context"
	"errors"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"

	"github.com/zeromicro/go-zero/core/logx"
)

type LoginLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewLoginLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LoginLogic {
	return &LoginLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *LoginLogic) Login(in *pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
	email := tool.NormalizeEmail(in.Email)
	userAuth, err := l.svcCtx.UserAuthClient.FindOneByEmail(l.ctx, email)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			tool.EqualizePasswordTiming(in.Password)
			return nil, model.ErrNotFound
		}
		return nil, err
	}

	// 同时兼容存量 MD5 与已升级的 bcrypt 哈希，作为 #95 上线前的回滚基线版本。
	match, _, err := tool.VerifyPassword(userAuth.Password, in.Password)
	if err != nil {
		return nil, err
	}
	if !match {
		if !tool.IsBcryptHash(userAuth.Password) {
			tool.EqualizePasswordTiming(in.Password)
		}
		return nil, model.ErrNotFound
	}

	return &pb.LoginVerifyResp{
		ID: userAuth.UserInfoID.String()[10:34],
	}, nil
}
