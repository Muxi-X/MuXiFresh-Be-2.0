package logic

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/tool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newLoginTestService(client *fakeAccountCenter) *svc.ServiceContext {
	resetLegacyRPCModesForTest()
	cfg := config.Config{}
	cfg.JwtAuth.AccessSecret = "login-secret"
	cfg.JwtAuth.AccessExpire = 3600
	return &svc.ServiceContext{Config: cfg, AccountCenterClient: client}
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
	if client.lastPasswordV2 != "pw" {
		t.Fatalf("LoginV2 must receive plaintext, got %q", client.lastPasswordV2)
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

func TestLoginCachesLegacyModeAfterUnimplemented(t *testing.T) {
	client := &fakeAccountCenter{loginV2Err: status.Error(codes.Unimplemented, "unknown method")}
	l := NewLoginLogic(context.Background(), newLoginTestService(client))
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err != nil {
		t.Fatalf("first fallback login failed: %v", err)
	}
	if client.loginV2Called != 1 || client.loginCalled != 1 {
		t.Fatalf("expected first V2 then legacy, v2=%d legacy=%d", client.loginV2Called, client.loginCalled)
	}
	// 模拟旧实例触发 breaker 后 V2 返回非 Unimplemented：缓存窗口内应直接走旧协议。
	client.loginV2Err = status.Error(codes.Unavailable, "circuit breaker open")
	if _, err := l.Login(&types.LoginReq{UserName: "user@example.com", Password: "pw"}); err != nil {
		t.Fatalf("cached legacy login failed: %v", err)
	}
	if client.loginV2Called != 1 || client.loginCalled != 2 {
		t.Fatalf("cached mode must skip V2, v2=%d legacy=%d", client.loginV2Called, client.loginCalled)
	}
}
