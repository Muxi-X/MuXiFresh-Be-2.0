package logic

import (
	"errors"

	"github.com/zeromicro/go-zero/core/breaker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// shouldFallbackToLegacy 判断 V2 RPC 的失败是否属于发布窗口内旧实例/熔断导致，
// 从而可以单请求降级到旧协议（由调用方确保旧协议只接收 MD5 摘要）。业务错误
// （例如密码错误、邮箱已注册）不做降级，避免掩盖真实结果或重复执行写入。
func shouldFallbackToLegacy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, breaker.ErrServiceUnavailable) {
		return true
	}
	// 只对明确未执行到新方法（旧实例 Unimplemented）或本地 breaker 直接拒绝降级；
	// Unavailable/DeadlineExceeded/DataLoss 可能已执行，读请求也避免误判。
	return status.Code(err) == codes.Unimplemented
}
