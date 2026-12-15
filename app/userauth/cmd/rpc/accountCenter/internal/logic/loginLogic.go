package logic

import (
	"errors"

	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"
	"context"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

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
			// 未注册与密码错误走相等耗时路径，避免时序枚举邮箱。
			tool.EqualizePasswordTiming(in.Password)
			return nil, model.ErrNotFound
		}
		return nil, err
	}

	match, needsUpgrade, err := tool.VerifyPassword(userAuth.Password, in.Password)
	if err != nil {
		return nil, err
	}
	if !match {
		// 存量 MD5 错密也要补一次等价 bcrypt 耗时，避免与未注册账号的耗时差异。
		if !tool.IsBcryptHash(userAuth.Password) {
			tool.EqualizePasswordTiming(in.Password)
		}
		return nil, model.ErrNotFound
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
