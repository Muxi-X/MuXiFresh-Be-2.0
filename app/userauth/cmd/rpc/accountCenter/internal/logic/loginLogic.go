package logic

import (
	"context"
	"crypto/subtle"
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

// Login 保留旧协议：入参 Password 为旧 API 预先计算的 MD5 摘要，仅用于
// 发布窗口内旧 API 调用新 RPC，避免明文密码在旧链路上被直接落库。
func (l *LoginLogic) Login(in *pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
	userAuth, err := l.svcCtx.UserAuthClient.FindOneByEmail(l.ctx, tool.NormalizeEmail(in.Email))
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			tool.EqualizePasswordTiming(in.Password)
			return nil, errors.New("email or password is wrong")
		}
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(userAuth.Password), []byte(in.Password)) != 1 {
		tool.EqualizePasswordTiming(in.Password)
		return nil, errors.New("email or password is wrong")
	}
	return &pb.LoginVerifyResp{
		ID: userAuth.UserInfoID.String()[10:34],
	}, nil
}

// LoginV2 接收明文密码，兼容存量 MD5 与 bcrypt 哈希，并在登录成功后把存量
// 无盐 MD5 透明升级为 bcrypt。
func (l *LoginLogic) LoginV2(in *pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
	email := tool.NormalizeEmail(in.Email)
	userAuth, err := l.svcCtx.UserAuthClient.FindOneByEmail(l.ctx, email)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			// 未注册与密码错误走相等耗时路径，避免时序枚举邮箱。
			tool.EqualizePasswordTiming(in.Password)
			return nil, errors.New("email or password is wrong")
		}
		return nil, err
	}

	match, needsUpgrade, err := tool.VerifyPassword(userAuth.Password, in.Password)
	if err != nil {
		return nil, err
	}
	if !match {
		// 仅在没有真正执行 bcrypt 比较的失败分支（存量 MD5 错密、bcrypt 账号超长密码）
		// 补齐等价耗时，避免重复比较放大耗时差异。
		if !tool.IsBcryptHash(userAuth.Password) || tool.PasswordTooLong(in.Password) {
			tool.EqualizePasswordTiming(in.Password)
		}
		return nil, errors.New("email or password is wrong")
	}
	if needsUpgrade {
		if tool.PasswordTooLong(in.Password) {
			// 旧 MD5 账号可能存在超过 bcrypt 72 字节上限的密码：允许登录但不升级，
			// 用户改密时再按新规则限制长度。
			l.Debugf("skip password hash upgrade for %s: password exceeds bcrypt limit", email)
		} else {
			// 存量无盐 MD5 在登录成功后透明升级为 bcrypt；用旧哈希做 CAS 条件，
			// 避免覆盖并发改密结果，升级失败不阻断登录。
			hashed, hashErr := tool.HashPassword(in.Password)
			if hashErr != nil {
				l.Errorf("upgrade password hash for %s failed: %v", email, hashErr)
			} else if upgraded, updateErr := l.svcCtx.UserAuthClient.UpgradePasswordIfMatch(
				l.ctx, email, userAuth.Password, hashed,
			); updateErr != nil {
				l.Errorf("upgrade password hash for %s failed: %v", email, updateErr)
			} else if !upgraded {
				l.Debugf("skip password hash upgrade for %s: stored hash changed concurrently", email)
			}
		}
	}

	return &pb.LoginVerifyResp{
		ID: userAuth.UserInfoID.String()[10:34],
	}, nil
}
