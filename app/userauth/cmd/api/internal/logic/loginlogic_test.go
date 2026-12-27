package logic

import (
	"context"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/tool"
	"github.com/zeromicro/go-zero/core/breaker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newLoginTestService(client *fakeAccountCenter) *svc.ServiceContext {
	cfg := config.Config{}
	cfg.JwtAuth.AccessSecret = "login-secret"
	cfg.JwtAuth.AccessExpire = 3600
	return &svc.ServiceContext{Config: cfg, AccountCenterClient: client}
}

func TestLoginForwardsLegacyLongPasswordToRPC(t *testing.T) {
	// 旧 MD5 账号可能存在超过 bcrypt 72 字节上限的密码，API 层不能提前拒绝。
	client := &fakeAccountCenter{}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))

	resp, err := l.Login(&types.LoginReq{
		UserName: "user@example.com",
		Password: strings.Repeat("中", 25),
	})
	if err != nil {
		t.Fatalf("long password should be forwarded to RPC: %v", err)
	}
	if client.loginV2Called != 1 {
		t.Fatalf("expected RPC LoginV2 to be called once, got %d", client.loginV2Called)
	}
	if client.lastPasswordV2 != strings.Repeat("中", 25) {
		t.Fatalf("LoginV2 must receive plaintext password, got %q", client.lastPasswordV2)
	}
	if resp == nil || resp.Token == "" {
		t.Fatal("expected a JWT token")
	}
}

func TestLoginUsesV2PlaintextProtocol(t *testing.T) {
	client := &fakeAccountCenter{}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err != nil {
		t.Fatalf("login failed: %v", err)
	}
	if client.loginV2Called != 1 || client.loginCalled != 0 {
		t.Fatalf("expected LoginV2 only, v2=%d legacy=%d", client.loginV2Called, client.loginCalled)
	}
}

func TestLoginFallsBackToLegacyMD5WhenV2Unimplemented(t *testing.T) {
	client := &fakeAccountCenter{loginV2Err: status.Error(codes.Unimplemented, "unknown method")}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err != nil {
		t.Fatalf("fallback login failed: %v", err)
	}
	if client.loginV2Called != 1 || client.loginCalled != 1 {
		t.Fatalf("expected V2 then legacy fallback, v2=%d legacy=%d", client.loginV2Called, client.loginCalled)
	}
	if client.lastLegacyPass != tool.EncryptedPasswordMD5("pw") {
		t.Fatalf("legacy fallback must send MD5 digest, got %q", client.lastLegacyPass)
	}
}

func TestLoginDoesNotFallbackOnOtherErrors(t *testing.T) {
	client := &fakeAccountCenter{loginV2Err: status.Error(codes.Unauthenticated, "bad credentials")}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err == nil {
		t.Fatal("expected login error")
	}
	if client.loginCalled != 0 {
		t.Fatalf("must not fallback on non-Unimplemented errors, legacy=%d", client.loginCalled)
	}
}

func TestLoginFallsBackWhenV2CircuitOpen(t *testing.T) {
	client := &fakeAccountCenter{loginV2Err: breaker.ErrServiceUnavailable}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err != nil {
		t.Fatalf("breaker fallback login failed: %v", err)
	}
	if client.loginV2Called != 1 || client.loginCalled != 1 {
		t.Fatalf("expected V2 then legacy fallback, v2=%d legacy=%d", client.loginV2Called, client.loginCalled)
	}
}

func TestLoginDoesNotCacheLegacyFallbackAcrossRequests(t *testing.T) {
	client := &fakeAccountCenter{loginV2Err: status.Error(codes.Unimplemented, "unknown method")}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err != nil {
		t.Fatalf("first fallback login failed: %v", err)
	}
	// 下一次请求必须重新探测 V2，避免新实例上线后长期降级导致 bcrypt 账号登录失败。
	client.loginV2Err = nil
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err != nil {
		t.Fatalf("second login failed: %v", err)
	}
	if client.loginV2Called != 2 || client.loginCalled != 1 {
		t.Fatalf("expected V2 retried without cache, v2=%d legacy=%d", client.loginV2Called, client.loginCalled)
	}
}

func TestLoginDoesNotFallbackOnAmbiguousV2Error(t *testing.T) {
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.DataLoss} {
		t.Run(code.String(), func(t *testing.T) {
			client := &fakeAccountCenter{loginV2Err: status.Error(code, "ambiguous failure")}
			l := NewLoginLogic(context.Background(), newLoginTestService(client))
			if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err == nil {
				t.Fatal("expected ambiguous V2 error to surface")
			}
			if client.loginCalled != 0 {
				t.Fatalf("must not fallback on %s, legacy=%d", code, client.loginCalled)
			}
		})
	}
}

func TestLoginPreservesOriginalErrorWhenLegacyFallbackFails(t *testing.T) {
	original := status.Error(codes.Unimplemented, "unknown method")
	client := &fakeAccountCenter{
		loginV2Err: original,
		loginErr:   status.Error(codes.Unavailable, "legacy unavailable"),
	}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	_, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"})
	if status.Code(err) != codes.Unimplemented || status.Convert(err).Message() != "unknown method" {
		t.Fatalf("fallback failure should preserve original V2 error, got %v", err)
	}
}

func TestLoginReturnsLegacyCredentialErrorOnFallback(t *testing.T) {
	client := &fakeAccountCenter{
		loginV2Err: status.Error(codes.Unimplemented, "unknown method"),
		loginErr:   status.Error(codes.Unknown, "email or password is wrong"),
	}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "bad"}); err == nil || status.Convert(err).Message() != "email or password is wrong" {
		t.Fatalf("expected legacy credential error, got %v", err)
	}
}
