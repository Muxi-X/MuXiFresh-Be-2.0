package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/logx"
)

type RegisterLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewRegisterLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RegisterLogic {
	return &RegisterLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *RegisterLogic) Register(in *pb.RegisterDataReq) (*pb.RegisterDataResp, error) {
	email := tool.NormalizeEmail(in.Email)
	// 先完成哈希再写库：哈希失败（如密码超过 bcrypt 72 字节）时不会留下只有 userinfo 的孤儿账号。
	hashedPassword, err := tool.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	userInfo := &model.UserInfo{
		Avatar:    l.svcCtx.Config.DefaultUserInfo.Avatar,
		NickName:  l.svcCtx.Config.DefaultUserInfo.NickName + "_" + tool.RandStringBytes(6),
		Email:     email,
		StudentID: globalKey.NULL,
		UserType:  globalKey.Freshman,
		UpdateAt:  time.Now(),
		CreateAt:  time.Now(),
	}
	if err := l.svcCtx.UserInfoClient.Insert(l.ctx, userInfo); err != nil {
		if model.IsDuplicateKey(err) {
			return nil, xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR)
		}
		return nil, err
	}
	if err := l.svcCtx.UserAuthClient.Insert(l.ctx, &model.UserAuth{
		Email:      email,
		Password:   hashedPassword,
		UserInfoID: userInfo.ID,
		UpdateAt:   time.Now(),
		CreateAt:   time.Now(),
	}); err != nil {
		// 邮箱唯一冲突：userinfo 插入成功但 userauth 已存在同邮箱，回滚本次 userinfo；
		// 两者同为重复键结果，返回"已注册"，不能让它留下孤儿 userinfo。
		if model.IsDuplicateKey(err) {
			l.rollbackUserInfo(userInfo.ID.Hex())
			return nil, xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR)
		}
		// 补偿：UserAuth 写入失败时回滚已插入的 userinfo，避免孤儿 userInfo
		// （注册两步写无事务，DB 抖动时 UserAuth 失败会留下无 auth 的 userinfo）
		l.rollbackUserInfo(userInfo.ID.Hex())
		return nil, err
	}
	return &pb.RegisterDataResp{
		ID: userInfo.ID.String()[10:34],
	}, nil
}

// rollbackUserInfo 使用独立的短超时上下文补偿删除，避免客户端取消导致 l.ctx 失效而留下孤儿资料。
func (l *RegisterLogic) rollbackUserInfo(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, delErr := l.svcCtx.UserInfoClient.Delete(ctx, id); delErr != nil {
		logx.WithContext(l.ctx).Errorf("register rollback userinfo %s failed: %v", id, delErr)
	}
}
