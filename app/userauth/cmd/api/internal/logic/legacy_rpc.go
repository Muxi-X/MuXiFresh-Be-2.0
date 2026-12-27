package logic

import (
	"errors"

	"github.com/zeromicro/go-zero/core/breaker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// shouldFallbackToLegacyWrite 用于 RegisterV2 / SetPasswordV2 等写操作：只有确认
// 请求未发送到服务端（旧方法不存在或本地熔断直接拒绝）才降级，避免服务端已提交
// 但响应丢失时再次写入 MD5 摘要或误报邮箱已注册。
func shouldFallbackToLegacyWrite(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, breaker.ErrServiceUnavailable) {
		return true
	}
	return status.Code(err) == codes.Unimplemented
}

// shouldFallbackToLegacyRead 用于只读 Login：只对明确未执行到新方法（旧实例
// Unimplemented）或本地 breaker 直接拒绝降级，避免瞬时 RPC 异常误报凭据错误。
func shouldFallbackToLegacyRead(err error) bool {
	return shouldFallbackToLegacyWrite(err)
}
