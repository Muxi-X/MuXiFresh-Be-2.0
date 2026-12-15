package logic

import (
	"context"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
)

func TestLoginForwardsLegacyLongPasswordToRPC(t *testing.T) {
	// 旧 MD5 账号可能存在超过 bcrypt 72 字节上限的密码，API 层不能提前拒绝。
	client := &fakeAccountCenter{}
	cfg := config.Config{}
	cfg.JwtAuth.AccessSecret = "login-secret"
	cfg.JwtAuth.AccessExpire = 3600
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{Config: cfg, AccountCenterClient: client})

	resp, err := l.Login(&types.LoginReq{
		UserName: "user@example.com",
		Password: strings.Repeat("中", 25),
	})
	if err != nil {
		t.Fatalf("long password should be forwarded to RPC: %v", err)
	}
	if client.loginCalled != 1 {
		t.Fatalf("expected RPC Login to be called once, got %d", client.loginCalled)
	}
	if resp == nil || resp.Token == "" {
		t.Fatal("expected a JWT token")
	}
}
