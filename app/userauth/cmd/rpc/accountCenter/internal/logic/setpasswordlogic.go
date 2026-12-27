package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"
	"context"
	"errors"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/logx"
)

type SetPasswordLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewSetPasswordLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetPasswordLogic {
	return &SetPasswordLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

// SetPassword 保留旧协议：入参 Password 已是旧 API 计算的 MD5 摘要，原样落库。
func (l *SetPasswordLogic) SetPassword(in *pb.SetPasswordReq) (*pb.SetPasswordResp, error) {
	return l.updatePassword(tool.NormalizeEmail(in.Email), in.Password)
}

// SetPasswordV2 接收明文密码并由 RPC 生成 bcrypt 哈希。
func (l *SetPasswordLogic) SetPasswordV2(in *pb.SetPasswordReq) (*pb.SetPasswordResp, error) {
	hashedPassword, err := tool.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	return l.updatePassword(tool.NormalizeEmail(in.Email), hashedPassword)
}

func (l *SetPasswordLogic) updatePassword(email, storedPassword string) (*pb.SetPasswordResp, error) {
	res, err := l.svcCtx.UserAuthClient.UpdateByEmail(l.ctx, &model.UserAuth{
		Email:    email,
		Password: storedPassword,
	})
	if err != nil {
		return nil, err
	}
	if res == nil || res.MatchedCount == 0 {
		return nil, errors.New("user not found")
	}
	return &pb.SetPasswordResp{
		Flag: true,
	}, nil
}
