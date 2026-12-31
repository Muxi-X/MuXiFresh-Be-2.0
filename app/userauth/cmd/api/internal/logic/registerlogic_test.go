package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/greet/response"
	"context"
	"errors"
	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"net"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"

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

// Use the actual Redis scripts instead of stubbing consumption/restoration.
func testEmailCodeStore(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	code.Load(config.Config{EmailCodeExpired: 10, CaptchaConf: &config.CaptchaConf{}},
		redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}))
	t.Cleanup(code.CloseEmailRedis)
	return server
}

func issueTestCode(t *testing.T, prefix, email, value string) {
	t.Helper()
	if _, err := code.SetEmailCode(prefix, email, value); err != nil {
		t.Fatal(err)
	}
}

func registerServiceContext(client accountcenterclient.AccountCenterClient) *svc.ServiceContext {
	cfg := config.Config{}
	cfg.JwtAuth.AccessSecret = "register-secret"
	cfg.JwtAuth.AccessExpire = 3600

	return &svc.ServiceContext{Config: cfg, AccountCenterClient: client}
}

func TestRegisterFailureRequiresFreshCode(t *testing.T) {
	testEmailCodeStore(t)
	const email = "user@example.com"
	issueTestCode(t, globalKey.Register, email, "ABCDEF")
	client := &fakeAccountCenter{registerErr: errors.New("register rpc failed")}
	l := NewRegisterLogic(context.Background(), registerServiceContext(client))
	req := &types.RegisterReq{Email: email, Password: "pw", VerifyCode: "ABCDEF"}
	if _, err := l.Register(req); response.ErrorMessage(err) != "注册结果未确认，请先尝试登录，未注册请重新获取验证码" {
		t.Fatalf("expected safe recovery guidance: %v", err)
	}
	client.registerErr = nil
	if _, err := l.Register(req); err == nil || client.registered != 1 {
		t.Fatalf("spent code reached the RPC: %v (%d calls)", err, client.registered)
	}
	issueTestCode(t, globalKey.Register, email, "NEW123")
	req.VerifyCode = "NEW123"
	if _, err := l.Register(req); err != nil || client.registered != 2 {
		t.Fatalf("fresh code should succeed: %v (%d calls)", err, client.registered)
	}
}

func TestSetEmailFailureRequiresFreshCode(t *testing.T) {
	testEmailCodeStore(t)
	const email = "user@example.com"
	issueTestCode(t, globalKey.SetEmail, email, "ABCDEF")
	client := &fakeAccountCenter{setEmailErr: errors.New("set email rpc failed")}
	ctx := context.WithValue(context.Background(), ctxData.CtxKeyJwtUserID, "507f1f77bcf86cd799439011")
	l := NewSetEmailLogic(ctx, registerServiceContext(client))
	req := &types.SetEmailReq{Email: email, VerifyCode: "ABCDEF"}
	if _, err := l.SetEmail(req); response.ErrorMessage(err) != "操作结果未确认，请检查当前绑定邮箱，必要时重新获取验证码" {
		t.Fatalf("expected safe recovery guidance: %v", err)
	}
	client.setEmailErr = nil
	if _, err := l.SetEmail(req); err == nil || client.setEmail != 1 {
		t.Fatalf("spent code reached the RPC: %v (%d calls)", err, client.setEmail)
	}
	issueTestCode(t, globalKey.SetEmail, email, "NEW123")
	req.VerifyCode = "NEW123"
	if _, err := l.SetEmail(req); err != nil || client.setEmail != 2 {
		t.Fatalf("fresh code should succeed: %v (%d calls)", err, client.setEmail)
	}
}

func TestInvalidInputsDoNotConsumeCode(t *testing.T) {
	testEmailCodeStore(t)
	const email = "user@example.com"
	client := &fakeAccountCenter{}
	ctx := context.Background()
	issueTestCode(t, globalKey.Register, email, "ABCDEF")
	l := NewRegisterLogic(ctx, registerServiceContext(client))
	if _, err := l.Register(&types.RegisterReq{Email: email, Password: strings.Repeat("p", 73), VerifyCode: "ABCDEF"}); err == nil || client.registered != 0 {
		t.Fatalf("invalid password reached RPC: %v", err)
	}
	if _, err := l.Register(&types.RegisterReq{Email: email, Password: "pw", VerifyCode: "ABCDEF"}); err != nil {
		t.Fatal(err)
	}

	issueTestCode(t, globalKey.SetEmail, email, "ABCDEF")
	set := NewSetEmailLogic(ctx, registerServiceContext(client))
	req := &types.SetEmailReq{Email: email, VerifyCode: "ABCDEF"}
	if _, err := set.SetEmail(req); err == nil || client.setEmail != 0 {
		t.Fatalf("missing identity reached RPC: %v", err)
	}
	set = NewSetEmailLogic(context.WithValue(ctx, ctxData.CtxKeyJwtUserID, "507f1f77bcf86cd799439011"), registerServiceContext(client))
	if _, err := set.SetEmail(req); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterStorageFailureDoesNotReachRPC(t *testing.T) {
	server := testEmailCodeStore(t)
	const email = "user@example.com"
	issueTestCode(t, globalKey.Register, email, "ABCDEF")
	client := &fakeAccountCenter{}
	l := NewRegisterLogic(context.Background(), registerServiceContext(client))
	req := &types.RegisterReq{Email: email, Password: "pw", VerifyCode: "ABCDEF"}
	server.SetError("ERR storage unavailable")
	if _, err := l.Register(req); response.ErrorMessage(err) != "验证服务繁忙，请稍后重试" || client.registered != 0 {
		t.Fatalf("storage failure reached RPC or returned wrong error: %v", err)
	}
	server.SetError("")
	if _, err := l.Register(req); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterUsesV2AndFallsBackToLegacyMD5(t *testing.T) {
	testEmailCodeStore(t)
	issueTestCode(t, globalKey.Register, "v2@example.com", "ABCDEF")
	issueTestCode(t, globalKey.Register, "old@example.com", "ABCDEF")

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
}

func TestRegisterDoesNotFallbackOnAmbiguousV2Error(t *testing.T) {
	for _, rpcCode := range []codes.Code{codes.DeadlineExceeded, codes.DataLoss, codes.Unavailable} {
		t.Run(rpcCode.String(), func(t *testing.T) {
			testEmailCodeStore(t)
			issueTestCode(t, globalKey.Register, "ambiguous@example.com", "ABCDEF")
			client := &fakeAccountCenter{registerV2Err: status.Error(rpcCode, "ambiguous failure")}
			l := NewRegisterLogic(context.Background(), registerServiceContext(client))
			if _, err := l.Register(&types.RegisterReq{Email: "ambiguous@example.com", Password: "pw", VerifyCode: "ABCDEF"}); err == nil {
				t.Fatal("expected ambiguous RegisterV2 error to surface")
			}
			if client.legacyRegistered != 0 {
				t.Fatalf("must not fallback to legacy Register on %s, calls=%d", rpcCode, client.legacyRegistered)
			}
			if ok, err := code.ConsumeEmailCode(globalKey.Register, "ambiguous@example.com", "ABCDEF"); err != nil || ok {
				t.Fatalf("ambiguous failure left an active code: %v, %v", ok, err)
			}
		})
	}
}

// Exercise real gRPC error serialization, not a hand-built status string.
type conflictingAccountServer struct {
	pb.UnimplementedAccountCenterClientServer
}

func (conflictingAccountServer) RegisterV2(context.Context, *pb.RegisterDataReq) (*pb.RegisterDataResp, error) {
	return nil, xerr.NewErrCode(xerr.EMAIL_REGISTERED_ERROR)
}
func (conflictingAccountServer) SetEmail(context.Context, *pb.SetEmailReq) (*pb.SetEmailResp, error) {
	return nil, errors.New("邮箱已被占用")
}

func TestConsumedCodeBusinessErrorsRemainPublic(t *testing.T) {
	testEmailCodeStore(t)
	const email = "user@example.com"
	issueTestCode(t, globalKey.Register, email, "ABCDEF")
	issueTestCode(t, globalKey.SetEmail, email, "ABCDEF")
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	pb.RegisterAccountCenterClientServer(server, conflictingAccountServer{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///local-test",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := pb.NewAccountCenterClientClient(conn)
	ctx := context.WithValue(context.Background(), ctxData.CtxKeyJwtUserID, "507f1f77bcf86cd799439011")
	_, err = NewRegisterLogic(ctx, registerServiceContext(client)).Register(&types.RegisterReq{Email: email, Password: "pw", VerifyCode: "ABCDEF"})
	if response.ErrorMessage(err) != "用户邮箱已经被注册" {
		t.Fatalf("registration conflict message: %v", err)
	}
	_, err = NewSetEmailLogic(ctx, registerServiceContext(client)).SetEmail(&types.SetEmailReq{Email: email, VerifyCode: "ABCDEF"})
	if response.ErrorMessage(err) != "邮箱已被占用" {
		t.Fatalf("email conflict message: %v", err)
	}
	for _, prefix := range []string{globalKey.Register, globalKey.SetEmail} {
		if ok, err := code.ConsumeEmailCode(prefix, email, "ABCDEF"); err != nil || ok {
			t.Fatalf("conflict restored code: %v %v", ok, err)
		}
	}
}
