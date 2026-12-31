package response

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/common/xerr"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func decodeBody(t *testing.T, recorder *httptest.ResponseRecorder) Body {
	t.Helper()
	var body Body
	if err := json.NewDecoder(recorder.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return body
}

func TestResponseUsesFrontendSuccessCode(t *testing.T) {
	recorder := httptest.NewRecorder()

	Response(recorder, map[string]bool{"flag": true}, nil)

	if recorder.Code != http.StatusOK {
		t.Fatalf("unexpected HTTP status: %d", recorder.Code)
	}

	body := decodeBody(t, recorder)
	if body.Code != http.StatusOK {
		t.Fatalf("expected application success code %d, got %d", http.StatusOK, body.Code)
	}
	if body.Msg != "OK" {
		t.Fatalf("unexpected success message: %q", body.Msg)
	}
}

func TestResponseMasksInternalErrorDetails(t *testing.T) {
	cases := []error{
		errors.New("mongo: connection refused at 10.0.0.1"),
		errors.New("rpc error: code = Unknown desc = mongo: server selection timeout"),
		&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")},
		// 未被分类的底层错误也必须默认返回通用文案。
		errors.New("READONLY You can't write against a read only replica."),
		hex.InvalidByteError('z'),
		errors.New("rpc error: code = Unknown desc = ErrCode:100001，ErrMsg:secret internal detail"),
	}
	for _, err := range cases {
		recorder := httptest.NewRecorder()
		Response(recorder, nil, err)

		body := decodeBody(t, recorder)
		if body.Code != -1 {
			t.Fatalf("expected application error code -1, got %d", body.Code)
		}
		if body.Msg != genericErrorMsg {
			t.Fatalf("expected generic error message for %v, got %q", err, body.Msg)
		}
		if strings.Contains(body.Msg, "mongo") || strings.Contains(body.Msg, "10.0.0.1") || strings.Contains(body.Msg, "READONLY") {
			t.Fatalf("internal error details leaked: %q", body.Msg)
		}
	}
}

func TestResponsePreservesExplicitBusinessErrors(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{errors.New("permission denied"), "permission denied"},
		{errors.New("verify code failed"), "verify code failed"},
		{errors.New("recruit setting version conflict"), "recruit setting version conflict"},
		{errors.New("邮箱已被占用"), "邮箱已被占用"},
		{errors.New("invalid objectId"), "invalid objectId"},
		{errors.New("the provided hex string is not a valid ObjectID"), "invalid objectId"},
		{errors.New("email or password is wrong"), "email or password is wrong"},
		{errors.New("截止时间格式应为 YYYY-MM-DD HH:mm:ss"), "截止时间格式应为 YYYY-MM-DD HH:mm:ss"},
		{errors.New("提交冲突，请重试"), "提交冲突，请重试"},
		{errors.New("rpc error: code = Unknown desc = ErrCode:200002，ErrMsg:用户邮箱已经被注册"), "用户邮箱已经被注册"},
	}
	for _, tc := range cases {
		recorder := httptest.NewRecorder()
		Response(recorder, nil, tc.err)

		body := decodeBody(t, recorder)
		if body.Code != -1 {
			t.Fatalf("expected application error code -1, got %d", body.Code)
		}
		if body.Msg != tc.want {
			t.Fatalf("unexpected message for %v: got %q want %q", tc.err, body.Msg, tc.want)
		}
	}
}

func TestResponseKeepsCodeErrorMessage(t *testing.T) {
	recorder := httptest.NewRecorder()

	Response(recorder, nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "邮件发送繁忙，请稍后重试"))

	body := decodeBody(t, recorder)
	if body.Code != -1 {
		t.Fatalf("expected application error code -1, got %d", body.Code)
	}
	if body.Msg != "邮件发送繁忙，请稍后重试" {
		t.Fatalf("unexpected error message: %q", body.Msg)
	}
}

func TestWriteErrorMapsStatusAndMessage(t *testing.T) {
	recorder := httptest.NewRecorder()
	WriteError(recorder, errors.New("permission denied"), http.StatusBadRequest)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("business error should keep default status, got %d", recorder.Code)
	}
	if body := decodeBody(t, recorder); body.Msg != "permission denied" {
		t.Fatalf("unexpected business error message: %q", body.Msg)
	}

	recorder = httptest.NewRecorder()
	WriteError(recorder, errors.New("mongo: connection refused"), http.StatusBadRequest)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("internal error should be 500, got %d", recorder.Code)
	}
	if body := decodeBody(t, recorder); body.Msg != genericErrorMsg {
		t.Fatalf("unexpected internal error message: %q", body.Msg)
	}
}

func TestResponseRejectsUnlistedLocalCodeErrorMessage(t *testing.T) {
	recorder := httptest.NewRecorder()
	Response(recorder, nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "mongo connection refused"))
	body := decodeBody(t, recorder)
	if body.Msg != genericErrorMsg {
		t.Fatalf("unlisted local CodeError message leaked: %q", body.Msg)
	}
}

func TestResponseAllowsNewAuthBusinessMessages(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{xerr.NewErrCodeMsg(xerr.REUQEST_PARAM_ERROR, "密码长度不能超过72字节"), "密码长度不能超过72字节"},
		{xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "验证服务繁忙，请稍后重试"), "验证服务繁忙，请稍后重试"},
		{xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "认证服务繁忙，请稍后重试"), "认证服务繁忙，请稍后重试"},
		{xerr.NewErrCodeMsg(xerr.VERIFY_CODE_ERROR, "验证码错误或已失效，请重新获取验证码"), "验证码错误或已失效，请重新获取验证码"},
		{xerr.NewErrMsg("注册结果未确认，请先尝试登录，未注册请重新获取验证码"), "注册结果未确认，请先尝试登录，未注册请重新获取验证码"},
		{xerr.NewErrMsg("注册已完成，请尝试登录"), "注册已完成，请尝试登录"},
		{xerr.NewErrMsg("操作未完成，请重新获取验证码"), "操作未完成，请重新获取验证码"},
		{xerr.NewErrMsg("操作结果未确认，请检查当前绑定邮箱，必要时重新获取验证码"), "操作结果未确认，请检查当前绑定邮箱，必要时重新获取验证码"},
		{xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR), "用户邮箱已经被注册"},
	}
	for _, tc := range cases {
		recorder := httptest.NewRecorder()
		Response(recorder, nil, tc.err)
		if body := decodeBody(t, recorder); body.Msg != tc.want {
			t.Fatalf("unexpected message for %v: got %q want %q", tc.err, body.Msg, tc.want)
		}
	}
}

func TestResponseHandlesWrappedGRPCStatusError(t *testing.T) {
	wrapped := fmt.Errorf("call failed: %w", status.Error(codes.Unknown, "permission denied"))
	recorder := httptest.NewRecorder()
	Response(recorder, nil, wrapped)
	if body := decodeBody(t, recorder); body.Msg != "permission denied" {
		t.Fatalf("wrapped gRPC status should be unwrapped, got %q", body.Msg)
	}

	codeErr := fmt.Errorf("rpc failed: %w", status.Error(codes.Unknown, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "密码长度不能超过72字节").Error()))
	recorder = httptest.NewRecorder()
	Response(recorder, nil, codeErr)
	if body := decodeBody(t, recorder); body.Msg != "密码长度不能超过72字节" {
		t.Fatalf("wrapped serialized CodeError should be preserved, got %q", body.Msg)
	}
}
