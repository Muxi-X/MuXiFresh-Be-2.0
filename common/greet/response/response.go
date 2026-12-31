package response

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"MuXiFresh-Be-2.0/common/xerr"

	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/rest/httpx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const successCode = http.StatusOK

// genericErrorMsg 用于未分类的内部错误，避免把驱动/网络等实现细节回传给客户端；
// 细节只写入服务端日志。
const genericErrorMsg = "服务器开小差啦,稍后再来试一试"

// allowedBusinessMessages 显式列出可以返回给前端的业务错误与稳定文案。
// 未列出的错误默认返回 genericErrorMsg，新增业务提示时必须同步补充到这里。
var allowedBusinessMessages = map[string]string{
	"permission denied": "permission denied",
	"invalid objectId":  "invalid objectId",
	"the provided hex string is not a valid ObjectID": "invalid objectId",
	"invalid form id":                            "invalid form id",
	"invalid rev":                                "invalid rev",
	"invalid cycle":                              "invalid cycle",
	"invalid deadline":                           "invalid deadline",
	"recruit setting version conflict":           "recruit setting version conflict",
	"deadline has been modified, please refresh": "deadline has been modified, please refresh",
	"entry form not found":                       "entry form not found",
	"comment has been modified, please refresh":  "comment has been modified, please refresh",
	"interview comment too long":                 "interview comment too long",
	"no permission to delete the comment":        "no permission to delete the comment",
	"verify code failed":                         "verify code failed",
	"do not match":                               "do not match",
	"email is empty":                             "email is empty",
	"not bind to email":                          "not bind to email",
	"student_id or password is wrong":            "student_id or password is wrong",
	"the student_id  already bind":               "the student_id  already bind",
	"邮箱已被占用":                                     "邮箱已被占用",
	"非法的邮箱地址":                                    "非法的邮箱地址",
	"非法的头像地址":                                    "非法的头像地址",
	"非法的资源地址":                                    "非法的资源地址",
	"非法的用户身份":                                    "非法的用户身份",
	"缺少用户身份":                                     "缺少用户身份",
	"身份缺失":                                       "身份缺失",
	"评论不存在":                                      "评论不存在",
	"无权访问该提交":                                    "无权访问该提交",
	"无权删除该评论":                                    "无权删除该评论",
	"无权评论该提交":                                    "无权评论该提交",
	"父评论不存在":                                     "父评论不存在",
	"父评论不属于该提交":                                  "父评论不属于该提交",
	"尚未创建进度":                                     "尚未创建进度",
	"尚未提交报名表":                                    "尚未提交报名表",
	"尚未报名，无权提交作业":                                "尚未报名，无权提交作业",
	"已是正式成员，无需重复报名":                              "已是正式成员，无需重复报名",
	"无权修改该报名表":                                   "无权修改该报名表",
	"无权创建该报名表":                                   "无权创建该报名表",
	"无权创建该进度":                                    "无权创建该进度",
	"无权查看该报名表":                                   "无权查看该报名表",
	"无权查看该进度":                                    "无权查看该进度",
	"无权提交作业":                                     "无权提交作业",
	"无权提交该组的作业":                                  "无权提交该组的作业",
	"未在报名时间内":                                    "未在报名时间内",
	"用户信息缺失，报名失败":                                "用户信息缺失，报名失败",
	"user not found":                             "user not found",
	"email or password is wrong":                 "email or password is wrong",
	"参数错误":                                       "参数错误",
	"邮件发送繁忙，请稍后重试":                               "邮件发送繁忙，请稍后重试",
	"验证码发送过于频繁，请稍后重试":                            "验证码发送过于频繁，请稍后重试",
	"请求过于频繁，请稍后重试":                               "请求过于频繁，请稍后重试",
	"服务繁忙，请稍后重试":                                 "服务繁忙，请稍后重试",
	"验证码请求过于频繁，请稍后重试":                            "验证码请求过于频繁，请稍后重试",
	"验证服务繁忙，请稍后重试":                               "验证服务繁忙，请稍后重试",
	"认证服务繁忙，请稍后重试":                               "认证服务繁忙，请稍后重试",
	"图形验证码错误或已失效":                                "图形验证码错误或已失效",
	"密码长度不能超过72字节":                               "密码长度不能超过72字节",
	"截止时间格式应为 YYYY-MM-DD HH:mm:ss":               "截止时间格式应为 YYYY-MM-DD HH:mm:ss",
	"提交冲突，请重试":                                   "提交冲突，请重试",

	"验证码错误或已失效，请重新获取验证码":           "验证码错误或已失效，请重新获取验证码",
	"注册结果未确认，请先尝试登录，未注册请重新获取验证码":   "注册结果未确认，请先尝试登录，未注册请重新获取验证码",
	"注册已完成，请尝试登录":                  "注册已完成，请尝试登录",
	"操作未完成，请重新获取验证码":               "操作未完成，请重新获取验证码",
	"操作结果未确认，请检查当前绑定邮箱，必要时重新获取验证码": "操作结果未确认，请检查当前绑定邮箱，必要时重新获取验证码",
}

type Body struct {
	Code int         `json:"code"`
	Msg  string      `json:"msg"`
	Data interface{} `json:"data,omitempty"`
}

func Response(w http.ResponseWriter, resp interface{}, err error) {
	var body Body
	if err != nil {
		body.Code = -1
		body.Msg = ErrorMessage(err)
	} else {
		body.Code = successCode
		body.Msg = "OK"
		body.Data = resp
	}
	httpx.OkJson(w, body)
}

// ErrorMessage 把错误映射为可返回给前端的稳定文案：仅显式允许的业务错误/业务码
// 保留消息，其余统一脱敏并记录原始错误。
func ErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var codeErr *xerr.CodeError
	if errors.As(err, &codeErr) {
		if msg, ok := publicCodeErrorMsg(codeErr.GetErrCode(), codeErr.GetErrMsg()); ok {
			return msg
		}
		logx.Errorf("response internal code error: %v", err)
		return genericErrorMsg
	}
	if msg, ok := serializedCodeErrorMessage(err); ok {
		return msg
	}
	detail := errorDetail(err)
	if msg, ok := allowedBusinessMessages[detail]; ok {
		return msg
	}
	logx.Errorf("response internal error: %v", err)
	return genericErrorMsg
}

// WriteError 以指定默认状态码返回安全错误体；未分类内部错误统一为 500。
func WriteError(w http.ResponseWriter, err error, defaultStatus int) {
	msg := ErrorMessage(err)
	status := defaultStatus
	if msg == genericErrorMsg {
		status = http.StatusInternalServerError
	}
	httpx.WriteJson(w, status, Body{Code: -1, Msg: msg})
}

// publicCodeErrorMsg 统一收口本地与跨 RPC 的 xerr.CodeError 文案：只允许白名单
// 文案或错误码对应的标准文案，防止任意错误信息伪装成业务提示直接返回给前端。
func publicCodeErrorMsg(code uint32, text string) (string, bool) {
	if text == "" {
		return "", false
	}
	if msg, ok := allowedBusinessMessages[text]; ok {
		return msg, true
	}
	if xerr.IsCodeErr(code) && text == xerr.MapErrMsg(code) {
		return text, true
	}
	return "", false
}

// serializedCodeErrorMessage 还原经 gRPC 传输的 xerr.CodeError 文本，
// 仅接受白名单文案或定义码对应的标准文案，防止未知错误伪装成业务提示。
func serializedCodeErrorMessage(err error) (string, bool) {
	msg := errorDetail(err)
	if !strings.HasPrefix(msg, "ErrCode:") {
		return "", false
	}
	rest := strings.TrimPrefix(msg, "ErrCode:")
	const marker = "，ErrMsg:"
	idx := strings.Index(rest, marker)
	if idx < 0 {
		return "", false
	}
	code, err := strconv.ParseUint(strings.TrimSpace(rest[:idx]), 10, 32)
	if err != nil {
		return "", false
	}
	if !xerr.IsCodeErr(uint32(code)) && uint32(code) != xerr.VERIFY_CODE_ERROR {
		return "", false
	}
	return publicCodeErrorMsg(uint32(code), rest[idx+len(marker):])
}

// errorDetail 优先通过 gRPC status 读取 Message（兼容上层 fmt.Errorf 包装），
// 保留字符串前缀解析作为旧格式兼容分支。
func errorDetail(err error) string {
	// 直接取原生 gRPC status 的 Message，避免 status.FromError 对包装错误用
	// err.Error() 覆盖原始 desc 导致业务文案丢失。
	type grpcStatusError interface{ GRPCStatus() *status.Status }
	var gsErr grpcStatusError
	if errors.As(err, &gsErr) {
		if st := gsErr.GRPCStatus(); st != nil && st.Code() != codes.OK {
			return st.Message()
		}
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "rpc error: code = ") {
		if idx := strings.Index(msg, " desc = "); idx >= 0 {
			msg = msg[idx+len(" desc = "):]
		}
	}
	return msg
}
