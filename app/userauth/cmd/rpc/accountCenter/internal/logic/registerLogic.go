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
			// 若上一次注册在不确定失败后保留了无 userauth 的 userinfo，则用本次
			// 已验证的邮箱验证码与密码完成续写，避免邮箱被永久占住。
			resumed, isResumed, resumeErr := l.resumeOrphanRegistration(email, storedPassword)
			if resumeErr != nil {
				return nil, resumeErr
			}
			if isResumed {
				return resumed, nil
			}
			return nil, xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR)
		}
		return nil, err
	}
	authErr := l.svcCtx.UserAuthClient.Insert(l.ctx, &model.UserAuth{
		Email:      email,
		Password:   storedPassword,
		UserInfoID: userInfo.ID,
		UpdateAt:   time.Now(),
		CreateAt:   time.Now(),
	})
	if authErr != nil {
		// 邮箱唯一冲突：userinfo 插入成功但 userauth 已存在同邮箱，回滚本次 userinfo；
		// 两者同为重复键结果，返回"已注册"，不能让它留下孤儿 userinfo。
		if model.IsDuplicateKey(authErr) {
			l.rollbackUserInfo(userInfo.ID.Hex())
			return nil, xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR)
		}
		return l.recoverUncertainUserAuth(userInfo.ID, email, storedPassword, authErr)
	}
	return registerResp(userInfo.ID), nil
}

// resumeOrphanRegistration 在 userinfo 已存在同邮箱时尝试续写缺失的 userauth。
// 只有 userinfo 无对应 userauth（上次不确定失败的保留行）且本次请求已通过验证码
// 校验时才继续；已有 userauth 的正常账号仍返回已注册。
func (l *RegisterLogic) resumeOrphanRegistration(email, storedPassword string) (*pb.RegisterDataResp, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	existing, err := l.svcCtx.UserInfoClient.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if _, authErr := l.svcCtx.UserAuthClient.FindOneByUserId(ctx, existing.ID); authErr == nil {
		return nil, false, nil
	} else if !errors.Is(authErr, model.ErrNotFound) {
		return nil, false, authErr
	}
	if err := l.svcCtx.UserAuthClient.Insert(ctx, &model.UserAuth{
		Email:      email,
		Password:   storedPassword,
		UserInfoID: existing.ID,
		UpdateAt:   time.Now(),
		CreateAt:   time.Now(),
	}); err != nil {
		if model.IsDuplicateKey(err) {
			return nil, false, nil
		}
		// 非重复键错误可能是写入已提交但响应丢失；按 userInfoID 反查确认，
		// 命中则视为续写成功，避免用户重试时被误报已注册。
		if auth, findErr := l.svcCtx.UserAuthClient.FindOneByUserId(ctx, existing.ID); findErr == nil && auth != nil {
			return registerResp(existing.ID), true, nil
		}
		return nil, false, err
	}
	return registerResp(existing.ID), true, nil
}

func registerResp(id primitive.ObjectID) *pb.RegisterDataResp {
	return &pb.RegisterDataResp{ID: id.String()[10:34]}
}

// recoverUncertainUserAuth 处理 UserAuth 写入超时/断连等不确定结果：在独立上下文中
// 重试一次幂等插入，再按 userInfoID 反查确认。若首次写入其实已提交，直接按注册成功
// 返回；确认未提交则回滚 userinfo；反查仍失败时保留 userinfo 记日志待人工对账。
func (l *RegisterLogic) recoverUncertainUserAuth(userInfoID primitive.ObjectID, email, storedPassword string, originalErr error) (*pb.RegisterDataResp, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	retryErr := l.svcCtx.UserAuthClient.Insert(ctx, &model.UserAuth{
		Email:      email,
		Password:   storedPassword,
		UserInfoID: userInfoID,
		UpdateAt:   time.Now(),
		CreateAt:   time.Now(),
	})
	if retryErr == nil {
		// 首次失败实际未提交，幂等重试已补齐 userauth，账号完整可用。
		return registerResp(userInfoID), nil
	}

	auth, findErr := l.svcCtx.UserAuthClient.FindOneByUserId(ctx, userInfoID)
	switch {
	case findErr == nil && auth != nil:
		if auth.UserInfoID == userInfoID {
			// 首次写入实际已提交（重试撞唯一键），直接返回成功。
			return registerResp(userInfoID), nil
		}
		logx.WithContext(l.ctx).Errorf("register recovery found mismatched userauth for userinfo %s", userInfoID.Hex())
		return nil, originalErr
	case errors.Is(findErr, model.ErrNotFound):
		if model.IsDuplicateKey(retryErr) {
			// 同邮箱被其他 userauth 占用，回滚本次 userinfo 并提示已注册。
			l.deleteUserInfo(ctx, userInfoID.Hex())
			return nil, xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR)
		}
		l.deleteUserInfo(ctx, userInfoID.Hex())
		return nil, originalErr
	default:
		logx.WithContext(l.ctx).Errorf("register recovery skipped for userinfo %s: userauth lookup failed: %v", userInfoID.Hex(), findErr)
		return nil, originalErr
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
