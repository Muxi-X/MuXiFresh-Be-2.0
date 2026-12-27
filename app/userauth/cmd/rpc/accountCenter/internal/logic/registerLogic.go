package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"errors"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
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

// Register 保留旧协议：入参 Password 已是旧 API 计算的 MD5 摘要，原样落库。
func (l *RegisterLogic) Register(in *pb.RegisterDataReq) (*pb.RegisterDataResp, error) {
	return l.createAccount(tool.NormalizeEmail(in.Email), in.Password)
}

// RegisterV2 接收明文密码，由 RPC 生成 bcrypt 哈希后再落库。
func (l *RegisterLogic) RegisterV2(in *pb.RegisterDataReq) (*pb.RegisterDataResp, error) {
	// 先完成哈希再写库：哈希失败（如密码超过 bcrypt 72 字节）时不会留下只有 userinfo 的孤儿账号。
	hashedPassword, err := tool.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	return l.createAccount(tool.NormalizeEmail(in.Email), hashedPassword)
}

func (l *RegisterLogic) createAccount(email, storedPassword string) (*pb.RegisterDataResp, error) {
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
		Password:   storedPassword,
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
		// 超时/连接中断等不确定失败：服务端可能已提交 userauth，先按 userInfoID
		// 反查确认，成功清理 userauth 后再删 userinfo，避免留下永久占用邮箱的孤立 auth。
		l.compensateUncertainRegister(userInfo.ID)
		return nil, err
	}
	return &pb.RegisterDataResp{
		ID: userInfo.ID.String()[10:34],
	}, nil
}

// compensateUncertainRegister 处理 UserAuth 写入结果不确定的补偿：先反查 userauth，
// 只有确认其不存在或已成功删除后才删除 userinfo；反查失败时保留 userinfo 待人工对账，
// 避免误删资料留下无法再注册的孤立 userauth。
func (l *RegisterLogic) compensateUncertainRegister(userInfoID primitive.ObjectID) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	auth, findErr := l.svcCtx.UserAuthClient.FindOneByUserId(ctx, userInfoID)
	switch {
	case findErr == nil:
		if auth != nil {
			if _, delErr := l.svcCtx.UserAuthClient.Delete(ctx, auth.ID.Hex()); delErr != nil {
				logx.WithContext(l.ctx).Errorf("register rollback userauth %s failed: %v", auth.ID.Hex(), delErr)
				return
			}
		}
		l.deleteUserInfo(ctx, userInfoID.Hex())
	case errors.Is(findErr, model.ErrNotFound):
		l.deleteUserInfo(ctx, userInfoID.Hex())
	default:
		logx.WithContext(l.ctx).Errorf("register compensation skipped for userinfo %s: userauth lookup failed: %v", userInfoID.Hex(), findErr)
	}
}

// rollbackUserInfo 使用独立的短超时上下文补偿删除，避免客户端取消导致 l.ctx 失效而留下孤儿资料。
func (l *RegisterLogic) rollbackUserInfo(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	l.deleteUserInfo(ctx, id)
}

func (l *RegisterLogic) deleteUserInfo(ctx context.Context, id string) {
	if _, delErr := l.svcCtx.UserInfoClient.Delete(ctx, id); delErr != nil {
		logx.WithContext(l.ctx).Errorf("register rollback userinfo %s failed: %v", id, delErr)
	}
}
