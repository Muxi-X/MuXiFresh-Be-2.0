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

// shouldFallbackToLegacyRead 用于只读 Login：除写操作可降级的信号外，Unavailable /
// DeadlineExceeded / DataLoss 也可以尝试旧协议兜底，失败不会改变服务端状态。
func shouldFallbackToLegacyRead(err error) bool {
	if err == nil {
		return false
	}
	if shouldFallbackToLegacyWrite(err) {
		return true
	}
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.DataLoss:
		return true
	default:
		return false
	}
}
