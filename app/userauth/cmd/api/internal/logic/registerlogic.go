package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"github.com/golang-jwt/jwt/v4"
	"google.golang.org/grpc/status"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type RegisterLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRegisterLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RegisterLogic {
	return &RegisterLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *RegisterLogic) Register(req *types.RegisterReq) (resp *types.RegisterResp, err error) {
	email, err := tool.ValidateEmail(req.Email)
	if err != nil {
		return nil, err
	}
	if tool.PasswordTooLong(req.Password) {
		return nil, xerr.NewErrCodeMsg(xerr.REUQEST_PARAM_ERROR, "密码长度不能超过72字节")
	}
	if err := consumeVerificationCode(globalKey.Register, email, req.VerifyCode); err != nil {
		return nil, err
	}

	//写入数据库
	legacyRegister := func() (*accountcenterclient.RegisterDataResp, error) {
		// 旧 Register 只接受 MD5 摘要，降级时必须先本地哈希，不能发送明文。
		return l.svcCtx.AccountCenterClient.Register(l.ctx, &accountcenterclient.RegisterDataReq{
			Email:    email,
			Password: tool.EncryptedPasswordMD5(req.Password),
		})
	}
	registerDataResp, err := l.svcCtx.AccountCenterClient.RegisterV2(l.ctx, &accountcenterclient.RegisterDataReq{
		Email:    email,
		Password: req.Password,
	})
	if shouldFallbackToLegacyWrite(err) {
		registerDataResp, err = legacyRegister()
	}
	if err != nil {
		// An ambiguous RPC failure may follow a successful database commit.
		if status.Convert(err).Message() == xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR).Error() {
			return nil, err
		}
		l.Errorf("register RPC failed: %s", status.Code(err))
		return nil, xerr.NewErrMsg("注册结果未确认，请先尝试登录，未注册请重新获取验证码")
	}
	//gen token
	tokenStr, err := l.getJwtToken(l.svcCtx.Config.JwtAuth.AccessSecret, time.Now().Unix(), l.svcCtx.Config.JwtAuth.AccessExpire, registerDataResp.ID)
	if err != nil {
		l.Error("register token signing failed")
		return nil, xerr.NewErrMsg("注册已完成，请尝试登录")
	}

	return &types.RegisterResp{
		Token: tokenStr,
	}, nil
}

// @secretKey: JWT 加解密密钥
// @iat: 时间戳
// @seconds: 过期时间，单位秒
// @payload: 数据载体
func (l *RegisterLogic) getJwtToken(secretKey string, iat, seconds int64, userID string) (string, error) {
	claims := make(jwt.MapClaims)
	claims["exp"] = iat + seconds
	claims["iat"] = iat
	claims[ctxData.CtxKeyJwtUserID] = userID
	token := jwt.New(jwt.SigningMethodHS256)
	token.Claims = claims
	return token.SignedString([]byte(secretKey))
}
