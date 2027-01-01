package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/common/xerr"
	"github.com/zeromicro/go-zero/core/logx"
)

// Map storage failures and invalid/consumed codes to distinct, safe messages.
func consumeVerificationCode(prefix, email, value string) error {
	ok, err := code.ConsumeEmailCode(prefix, email, value)
	if err != nil {
		logx.Error("consume email verification code failed")
		return xerr.NewErrMsg("验证服务繁忙，请稍后重试")
	}
	if !ok {
		return xerr.NewErrCodeMsg(xerr.VERIFY_CODE_ERROR, "验证码错误或已失效，请重新获取验证码")
	}
	return nil
}
