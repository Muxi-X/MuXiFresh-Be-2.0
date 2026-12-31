package logic

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"

	"google.golang.org/grpc"
)

// fakeAccountCenter records calls and returns the configured error, so the
// caller-level failure/retry behaviour can be exercised without a live RPC.
type fakeAccountCenter struct {
	registerErr        error
	registerV2Err      error
	setEmailErr        error
	setPasswordErr     error
	setPasswordV2Err   error
	registered         int
	legacyRegistered   int
	setEmail           int
	loginCalled        int
	loginErr           error
	loginV2Called      int
	loginV2Err         error
	loginID            string
	lastLegacyPass     string
	lastPasswordV2     string
	lastLegacyRegister string
	lastLegacySetPass  string
	setPasswordCalled  int
	setPasswordV2Calls int
	lastSetPass        string
	lastSetPassV2      string
}

func (f *fakeAccountCenter) Register(_ context.Context, in *accountcenterclient.RegisterDataReq, _ ...grpc.CallOption) (*accountcenterclient.RegisterDataResp, error) {
	f.legacyRegistered++
	f.lastLegacyRegister = in.Password
	if f.registerErr != nil {
		return nil, f.registerErr
	}
	return &accountcenterclient.RegisterDataResp{ID: "507f1f77bcf86cd799439011"}, nil
}

func (f *fakeAccountCenter) RegisterV2(context.Context, *accountcenterclient.RegisterDataReq, ...grpc.CallOption) (*accountcenterclient.RegisterDataResp, error) {
	f.registered++
	if f.registerV2Err != nil {
		return nil, f.registerV2Err
	}
	if f.registerErr != nil {
		return nil, f.registerErr
	}
	return &accountcenterclient.RegisterDataResp{ID: "507f1f77bcf86cd799439011"}, nil
}

func (f *fakeAccountCenter) loginResponse() *accountcenterclient.LoginVerifyResp {
	id := f.loginID
	if id == "" {
		id = "507f1f77bcf86cd799439011"
	}
	return &accountcenterclient.LoginVerifyResp{ID: id}
}

func (f *fakeAccountCenter) Login(_ context.Context, in *accountcenterclient.LoginVerifyReq, _ ...grpc.CallOption) (*accountcenterclient.LoginVerifyResp, error) {
	f.loginCalled++
	f.lastLegacyPass = in.Password
	if f.loginErr != nil {
		return nil, f.loginErr
	}
	return f.loginResponse(), nil
}

func (f *fakeAccountCenter) LoginV2(_ context.Context, in *accountcenterclient.LoginVerifyReq, _ ...grpc.CallOption) (*accountcenterclient.LoginVerifyResp, error) {
	f.loginV2Called++
	f.lastPasswordV2 = in.Password
	if f.loginV2Err != nil {
		return nil, f.loginV2Err
	}
	return f.loginResponse(), nil
}

func (f *fakeAccountCenter) SetPassword(_ context.Context, in *accountcenterclient.SetPasswordReq, _ ...grpc.CallOption) (*accountcenterclient.SetPasswordResp, error) {
	f.setPasswordCalled++
	f.lastSetPass = in.Password
	if f.setPasswordErr != nil {
		return nil, f.setPasswordErr
	}
	return &accountcenterclient.SetPasswordResp{Flag: true}, nil
}

func (f *fakeAccountCenter) SetPasswordV2(_ context.Context, in *accountcenterclient.SetPasswordReq, _ ...grpc.CallOption) (*accountcenterclient.SetPasswordResp, error) {
	f.setPasswordV2Calls++
	f.lastSetPassV2 = in.Password
	if f.setPasswordV2Err != nil {
		return nil, f.setPasswordV2Err
	}
	return &accountcenterclient.SetPasswordResp{Flag: true}, nil
}

func (f *fakeAccountCenter) CcnuLogin(context.Context, *accountcenterclient.CcnuLoginReq, ...grpc.CallOption) (*accountcenterclient.CcnuLoginResp, error) {
	return &accountcenterclient.CcnuLoginResp{}, nil
}

func (f *fakeAccountCenter) SetStudentID(context.Context, *accountcenterclient.SetStudentIDReq, ...grpc.CallOption) (*accountcenterclient.SetStudentIDResp, error) {
	return &accountcenterclient.SetStudentIDResp{}, nil
}

func (f *fakeAccountCenter) SetEmail(context.Context, *accountcenterclient.SetEmailReq, ...grpc.CallOption) (*accountcenterclient.SetEmailResp, error) {
	f.setEmail++
	if f.setEmailErr != nil {
		return nil, f.setEmailErr
	}
	return &accountcenterclient.SetEmailResp{Flag: true}, nil
}

func stubRegisterSeams(t *testing.T, verify bool) *[]restoreCall {
	t.Helper()

	previousVerify := verifyRegisterCode
	previousRestore := restoreRegisterCode

	restores := &[]restoreCall{}
	verifyRegisterCode = func(prefix, key, value string) string {
		if verify {
			return "test-receipt"
		}
		return ""
	}
	restoreRegisterCode = func(prefix, key, value, receipt string) error {
		*restores = append(*restores, restoreCall{prefix: prefix, key: key, value: value, receipt: receipt})
		return nil
	}
	t.Cleanup(func() {
		verifyRegisterCode = previousVerify
		restoreRegisterCode = previousRestore
	})

	return restores
}

func stubSetEmailSeams(t *testing.T, verify bool) *[]restoreCall {
	t.Helper()

	previousVerify := verifySetEmailCode
	previousRestore := restoreSetEmailCode

	restores := &[]restoreCall{}
	verifySetEmailCode = func(prefix, key, value string) string {
		if verify {
			return "test-receipt"
		}
		return ""
	}
	restoreSetEmailCode = func(prefix, key, value, receipt string) error {
		*restores = append(*restores, restoreCall{prefix: prefix, key: key, value: value, receipt: receipt})
		return nil
	}
	t.Cleanup(func() {
		verifySetEmailCode = previousVerify
		restoreSetEmailCode = previousRestore
	})

	return restores
}

func registerServiceContext(client accountcenterclient.AccountCenterClient) *svc.ServiceContext {
	cfg := config.Config{}
	cfg.JwtAuth.AccessSecret = "register-secret"
	cfg.JwtAuth.AccessExpire = 3600

	return &svc.ServiceContext{Config: cfg, AccountCenterClient: client}
}

func TestRegisterRestoresCodeWhenRPCFailsThenRetries(t *testing.T) {
	restores := stubRegisterSeams(t, true)

	client := &fakeAccountCenter{registerErr: errors.New("register rpc failed")}
	l := NewRegisterLogic(context.Background(), registerServiceContext(client))

	req := &types.RegisterReq{Email: "user@example.com", Password: "pw", VerifyCode: "ABCDEF"}
	if _, err := l.Register(req); err == nil {
		t.Fatal("expected the RPC failure to surface as an error")
	}
	if len(*restores) != 1 || (*restores)[0] != (restoreCall{prefix: globalKey.Register, key: "user@example.com", value: "ABCDEF", receipt: "test-receipt"}) {
		t.Fatalf("expected the code to be restored once, got %v", *restores)
	}

	// 修复后重试：同一个码应当能再次走通完整流程。这里 verify/restore 均被 stub，
	// 只验证「失败后仍能再次到达 RPC」；验证码恢复后真实可用由 code 包测试覆盖。
	client.registerErr = nil
	if _, err := l.Register(req); err != nil {
		t.Fatalf("retry with the same code must succeed, got %v", err)
	}
	if client.registered != 2 {
		t.Fatalf("expected the retry to reach the RPC, got %d calls", client.registered)
	}
}

func TestSetEmailRestoresCodeWhenRPCFailsThenRetries(t *testing.T) {
	restores := stubSetEmailSeams(t, true)

	client := &fakeAccountCenter{setEmailErr: errors.New("set email rpc failed")}
	l := NewSetEmailLogic(context.Background(), registerServiceContext(client))

	req := &types.SetEmailReq{Email: "user@example.com", VerifyCode: "ABCDEF"}
	if _, err := l.SetEmail(req); err == nil {
		t.Fatal("expected the RPC failure to surface as an error")
	}
	if len(*restores) != 1 || (*restores)[0] != (restoreCall{prefix: globalKey.SetEmail, key: "user@example.com", value: "ABCDEF", receipt: "test-receipt"}) {
		t.Fatalf("expected the code to be restored once, got %v", *restores)
	}

	client.setEmailErr = nil
	if _, err := l.SetEmail(req); err != nil {
		t.Fatalf("retry with the same code must succeed, got %v", err)
	}
	if client.setEmail != 2 {
		t.Fatalf("expected the retry to reach the RPC, got %d calls", client.setEmail)
	}
}

func TestRegisterUsesV2AndFallsBackToLegacyMD5(t *testing.T) {
	restores := stubRegisterSeams(t, true)

	client := &fakeAccountCenter{}
	l := NewRegisterLogic(context.Background(), registerServiceContext(client))
	if _, err := l.Register(&types.RegisterReq{Email: "v2@example.com", Password: "pw", VerifyCode: "ABCDEF"}); err != nil {
		t.Fatalf("register v2 failed: %v", err)
	}
	if client.registered != 1 || client.legacyRegistered != 0 {
		t.Fatalf("expected RegisterV2 only, v2=%d legacy=%d", client.registered, client.legacyRegistered)
	}

	// 命中尚未升级的旧 RPC 时降级到旧 Register，但只能发送 MD5 摘要，不能发明文。
	client = &fakeAccountCenter{registerV2Err: status.Error(codes.Unimplemented, "unknown method")}
	l = NewRegisterLogic(context.Background(), registerServiceContext(client))
	if _, err := l.Register(&types.RegisterReq{Email: "old@example.com", Password: "pw", VerifyCode: "ABCDEF"}); err != nil {
		t.Fatalf("legacy fallback register failed: %v", err)
	}
	if client.legacyRegistered != 1 {
		t.Fatalf("expected fallback to legacy Register, got %d calls", client.legacyRegistered)
	}
	if client.lastLegacyRegister != tool.EncryptedPasswordMD5("pw") {
		t.Fatalf("legacy Register must receive MD5 digest, got %q", client.lastLegacyRegister)
	}
	if len(*restores) != 0 {
		t.Fatalf("successful fallback must not restore code")
	}
}

func TestRegisterDoesNotFallbackOnAmbiguousV2Error(t *testing.T) {
	for _, code := range []codes.Code{codes.DeadlineExceeded, codes.DataLoss, codes.Unavailable} {
		t.Run(code.String(), func(t *testing.T) {
			restores := stubRegisterSeams(t, true)
			client := &fakeAccountCenter{registerV2Err: status.Error(code, "ambiguous failure")}
			l := NewRegisterLogic(context.Background(), registerServiceContext(client))
			if _, err := l.Register(&types.RegisterReq{Email: "ambiguous@example.com", Password: "pw", VerifyCode: "ABCDEF"}); err == nil {
				t.Fatal("expected ambiguous RegisterV2 error to surface")
			}
			if client.legacyRegistered != 0 {
				t.Fatalf("must not fallback to legacy Register on %s, calls=%d", code, client.legacyRegistered)
			}
			if len(*restores) != 1 {
				t.Fatalf("failed register must restore verification code")
			}
		})
	}
}
