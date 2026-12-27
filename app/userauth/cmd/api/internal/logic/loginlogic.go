package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/tool"
	"context"
	"github.com/golang-jwt/jwt/v4"
	"google.golang.org/grpc/status"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type LoginLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewLoginLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LoginLogic {
	return &LoginLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *LoginLogic) Login(req *types.LoginReq) (resp *types.LoginResp, err error) {
	var loginResp *accountcenterclient.LoginVerifyResp
	legacyLogin := func() (*accountcenterclient.LoginVerifyResp, error) {
		// 旧 Login 只接受旧 API 计算的 MD5 摘要，不能把明文发给旧 RPC。
		return l.svcCtx.AccountCenterClient.Login(l.ctx, &accountcenterclient.LoginVerifyReq{
			Email:    req.UserName,
			Password: tool.EncryptedPasswordMD5(req.Password),
		})
	}

	loginResp, err = l.svcCtx.AccountCenterClient.LoginV2(l.ctx, &accountcenterclient.LoginVerifyReq{
		Email:    req.UserName,
		Password: req.Password,
	})
	if shouldFallbackToLegacyRead(err) {
		originalErr := err
		legacyResp, legacyErr := legacyLogin()
		switch {
		case legacyErr == nil:
			loginResp, err = legacyResp, nil
		case isInvalidCredentialsError(legacyErr):
			err = legacyErr
		default:
			// 降级请求也失败时保留原始 V2 服务错误，避免用旧协议错误覆盖。
			_ = originalErr
		}
	}
	if err != nil {
		return nil, err
	}

	token, err := l.getJwtToken(l.svcCtx.Config.JwtAuth.AccessSecret, time.Now().Unix(), l.svcCtx.Config.JwtAuth.AccessExpire, loginResp.ID)
	if err != nil {
		return nil, err
	}

	return &types.LoginResp{Token: token}, nil
}

func isInvalidCredentialsError(err error) bool {
	if err == nil {
		return false
	}
	if err.Error() == "email or password is wrong" {
		return true
	}
	if st, ok := status.FromError(err); ok {
		return st.Message() == "email or password is wrong"
	}
	return false
}

// @secretKey: JWT 加解密密钥
// @iat: 时间戳
// @seconds: 过期时间，单位秒
// @payload: 数据载体
func (l *LoginLogic) getJwtToken(secretKey string, iat, seconds int64, userID string) (string, error) {
	claims := make(jwt.MapClaims)
	claims["exp"] = iat + seconds
	claims["iat"] = iat
	claims[ctxData.CtxKeyJwtUserID] = userID
	token := jwt.New(jwt.SigningMethodHS256)
	token.Claims = claims
	return token.SignedString([]byte(secretKey))
}
