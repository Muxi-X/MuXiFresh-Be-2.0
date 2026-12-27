package logic

import (
	"context"

	"MuXiFresh-Be-2.0/app/user/cmd/rpc/user/internal/svc"
	"MuXiFresh-Be-2.0/app/user/cmd/rpc/user/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

type SetUserInfoLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewSetUserInfoLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetUserInfoLogic {
	return &SetUserInfoLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *SetUserInfoLogic) SetUserInfo(in *pb.SetUserInfoReq) (*pb.SetUserInfoResp, error) {

	avatar, err := tool.ValidateAvatarURL(in.Avatar)
	if err != nil {
		return nil, err
	}
	uid, err := primitive.ObjectIDFromHex(in.UserId)
	if err != nil {
		return nil, err
	}
	userInfo := &model.UserInfo{
		ID:     uid,
		Avatar: avatar,
		Name:   in.Name,
		School: in.School,
		QQ:     in.QQ,
	}
	if in.NickName != globalKey.NULL {
		userInfo.NickName = in.NickName
	}
	result, err := l.svcCtx.UserInfoModel.UpdateProfileByID(l.ctx, userInfo)
	if err != nil {
		return nil, err
	}
	if result.MatchedCount == 0 {
		return nil, model.ErrNotFound
	}
	return &pb.SetUserInfoResp{
		Flag: true,
	}, nil
}
