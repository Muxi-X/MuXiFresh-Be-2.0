package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"fmt"
	"github.com/golang-jwt/jwt/v4"
	"google.golang.org/grpc/codes"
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

// Overridable seams so the failure/restore path stays testable without Redis.
var (
	verifyRegisterCode  = code.VerifyEmailCode
	restoreRegisterCode = code.RestoreEmailCode
)

func (l *RegisterLogic) Register(req *types.RegisterReq) (resp *types.RegisterResp, err error) {
	email, err := tool.ValidateEmail(req.Email)
	if err != nil {
		return nil, err
	}
	if tool.PasswordTooLong(req.Password) {
		return nil, xerr.NewErrCodeMsg(xerr.REUQEST_PARAM_ERROR, "密码长度不能超过72字节")
	}
	//verify code
	if ok := verifyRegisterCode(globalKey.Register, email, req.VerifyCode); !ok {
		return nil, fmt.Errorf("verify code failed")
	}

	//写入数据库
	legacyRegister := func() (*accountcenterclient.RegisterDataResp, error) {
		// 旧 Register 只接受 MD5 摘要，降级时必须先本地哈希，不能发送明文。
		return l.svcCtx.AccountCenterClient.Register(l.ctx, &accountcenterclient.RegisterDataReq{
			Email:    email,
			Password: tool.EncryptedPasswordMD5(req.Password),
		})
	}
	var registerDataResp *accountcenterclient.RegisterDataResp
	if legacyRPCModeActive("register") {
		registerDataResp, err = legacyRegister()
	} else {
		registerDataResp, err = l.svcCtx.AccountCenterClient.RegisterV2(l.ctx, &accountcenterclient.RegisterDataReq{
			Email:    email,
			Password: req.Password,
		})
		if status.Code(err) == codes.Unimplemented {
			markLegacyRPCMode("register")
			registerDataResp, err = legacyRegister()
		}
	}
	if err != nil {
		l.restoreCode(email, req.VerifyCode)
		return nil, err
	}
	//gen token
	tokenStr, err := l.getJwtToken(l.svcCtx.Config.JwtAuth.AccessSecret, time.Now().Unix(), l.svcCtx.Config.JwtAuth.AccessExpire, registerDataResp.ID)
	if err != nil {
		return nil, err
	}

	return &types.RegisterResp{
		Token: tokenStr,
	}, nil
}

// restoreCode puts the consumed code back when the follow-up step failed, so a
// retry with the same code still works.
func (l *RegisterLogic) restoreCode(email, verifyCode string) {
	if err := restoreRegisterCode(globalKey.Register, email, verifyCode); err != nil {
		l.Errorf("restore register code for %s failed: %v", email, err)
	}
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
