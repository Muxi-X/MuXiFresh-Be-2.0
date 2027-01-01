package logic

import (
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"github.com/golang-jwt/jwt/v4"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type AuthSetPasswordLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewAuthSetPasswordLogic(ctx context.Context, svcCtx *svc.ServiceContext) *AuthSetPasswordLogic {
	return &AuthSetPasswordLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// Allow tests to simulate a token signing failure.
var signAuthSetPasswordToken = getJwtToken

func (l *AuthSetPasswordLogic) AuthSetPassword(req *types.AuthSetPasswordReq) (resp *types.AuthSetPasswordResp, err error) {

	email, err := tool.ValidateEmail(req.Email)
	if err != nil {
		return nil, err
	}
	if err := consumeVerificationCode(globalKey.SetPassword, email, req.VerifyCode); err != nil {
		return nil, err
	}
	//gen auth token
	AuthSetPasswordToken, err := signAuthSetPasswordToken(l.svcCtx.Config.JwtAuthChPass.AccessSecret, time.Now().Unix(), l.svcCtx.Config.JwtAuthChPass.AccessExpire, email)
	if err != nil {
		l.Error("password reset token signing failed")
		return nil, xerr.NewErrMsg("操作未完成，请重新获取验证码")
	}
	return &types.AuthSetPasswordResp{
		AuthSetPasswordToken: AuthSetPasswordToken,
	}, nil
}

func getJwtToken(secretKey string, iat, seconds int64, email string) (string, error) {
	claims := make(jwt.MapClaims)
	claims["exp"] = iat + seconds
	claims["iat"] = iat
	claims[ctxData.CtxKeyJwtEmail] = email
	token := jwt.New(jwt.SigningMethodHS256)
	token.Claims = claims
	return token.SignedString([]byte(secretKey))
}
