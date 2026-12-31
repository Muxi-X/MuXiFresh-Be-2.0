package logic

import (
	"context"
	"strings"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/mailer"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"

	"github.com/zeromicro/go-zero/core/logx"
)

type SendVerificationCodeLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

// verifyCaptcha 可在测试中替换，避免依赖真实 Redis 与图片生成。
// 返回错误时用于区分验证码不匹配与 Redis 等存储异常。
var verifyCaptcha = func(id, answer string) (bool, error) {
	return code.NewCaptcha().VerifyCaptchaWithError(id, answer)
}

func NewSendVerificationCodeLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SendVerificationCodeLogic {
	return &SendVerificationCodeLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// SendVerificationCode 生成验证码并同步写入 Redis，然后交给进程内队列投递邮件。
// 队列满或已关闭时回滚验证码，接口成功仅表示写入并入队；重发可能覆盖旧码。
func (l *SendVerificationCodeLogic) SendVerificationCode(req *types.SendEmailCodeReq) (resp *types.SendEmailCodeResp, err error) {
	email, err := tool.ValidateEmail(req.Email)
	if err != nil {
		return nil, err
	}
	// The HTTP parser enforces the same enum; keep the store boundary safe for
	// any other caller too, before consuming captcha or quota.
	switch req.Type {
	case globalKey.Register, globalKey.SetPassword, globalKey.SetEmail:
	default:
		return nil, xerr.NewErrCode(xerr.REUQEST_PARAM_ERROR)
	}
	// 图形验证码强制校验由配置开关控制：前端 #51 适配前默认关闭，保留旧客户端
	// 只传 email/type 的兼容性；开启后空 id/空答案必须直接拒绝，不能依赖验证码库
	// 对空 key 的比较结果。
	if l.svcCtx.Config.EnforceSendCodeCaptcha {
		if strings.TrimSpace(req.ImageID) == "" || strings.TrimSpace(req.VerifyCode) == "" {
			return nil, xerr.NewErrCodeMsg(xerr.VERIFY_CODE_ERROR, "图形验证码错误或已失效")
		}
		captchaOK, err := verifyCaptcha(req.ImageID, req.VerifyCode)
		if err != nil {
			l.Error("verify captcha failed")
			return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "验证服务繁忙，请稍后重试")
		}
		if !captchaOK {
			return nil, xerr.NewErrCodeMsg(xerr.VERIFY_CODE_ERROR, "图形验证码错误或已失效")
		}
	}
	// 发码尝试配额按邮箱统计，在参数/图形验证码校验通过后扣减，不再回补。
	allowed, err := code.TakeSendCodeQuota(l.ctx, email)
	if err != nil {
		l.Error("check send code quota failed")
		return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "服务繁忙，请稍后重试")
	}
	if !allowed {
		return nil, xerr.NewErrCodeMsg(xerr.TOO_MANY_REQUESTS_ERROR, "验证码发送过于频繁，请稍后重试")
	}
	// Persist before enqueueing; the worker checks the current generation.
	randCode := tool.RandStringBytes(6)
	generation, err := code.SetEmailCode(req.Type, email, randCode)
	if err != nil {
		l.Error("store email verification code failed")
		return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "邮件发送繁忙，请稍后重试")
	}

	body := mailer.Message{
		Email:         email,
		Type:          req.Type,
		RandCode:      randCode,
		Generation:    generation,
		ExpireMinutes: code.EmailCodeExpired,
	}

	if err = l.svcCtx.Mailer.EnqueueContext(l.ctx, body); err != nil {
		if err := code.DelEmailCodeIfMatch(req.Type, email, randCode, generation); err != nil {
			l.Error("revoke unqueued verification code failed")
		}
		// 队列满/已关闭是运维状态而非用户输入问题，日志记细节，
		// 返回给前端的是稳定文案，避免把队列实现泄露成提示语。
		l.Errorf("enqueue verification email for type %s failed: %v", req.Type, err)
		return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "邮件发送繁忙，请稍后重试")
	}

	return &types.SendEmailCodeResp{Flag: true}, nil
}
