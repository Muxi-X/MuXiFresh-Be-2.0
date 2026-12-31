package logic

import (
	"context"
	"errors"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/globalKey"
)

func newAuthSetPasswordLogic() *AuthSetPasswordLogic {
	cfg := config.Config{}
	cfg.JwtAuthChPass.AccessSecret = "chpass-secret"
	cfg.JwtAuthChPass.AccessExpire = 3600

	return NewAuthSetPasswordLogic(context.Background(), &svc.ServiceContext{Config: cfg})
}

func TestAuthSetPasswordSigningFailureRequiresFreshCode(t *testing.T) {
	testEmailCodeStore(t)
	const email = "user@example.com"
	issueTestCode(t, globalKey.SetPassword, email, "ABCDEF")
	original := signAuthSetPasswordToken
	t.Cleanup(func() { signAuthSetPasswordToken = original })
	signAuthSetPasswordToken = func(secretKey string, iat, seconds int64, email string) (string, error) {
		return "", errors.New("sign failed")
	}
	l := newAuthSetPasswordLogic()
	req := &types.AuthSetPasswordReq{Email: email, VerifyCode: "ABCDEF"}
	if _, err := l.AuthSetPassword(req); err == nil {
		t.Fatal("expected signing error")
	}
	signAuthSetPasswordToken = original
	if _, err := l.AuthSetPassword(req); err == nil {
		t.Fatal("spent code must not work")
	}
	issueTestCode(t, globalKey.SetPassword, email, "NEW123")
	req.VerifyCode = "NEW123"
	if resp, err := l.AuthSetPassword(req); err != nil || resp.AuthSetPasswordToken == "" {
		t.Fatalf("fresh code should succeed: %v", err)
	}
	if _, err := l.AuthSetPassword(req); err == nil {
		t.Fatal("successful code must not be reusable")
	}
}

func TestAuthSetPasswordRejectsWrongCodeWithoutConsuming(t *testing.T) {
	testEmailCodeStore(t)
	const email = "user@example.com"
	issueTestCode(t, globalKey.SetPassword, email, "ABCDEF")
	l := newAuthSetPasswordLogic()
	req := &types.AuthSetPasswordReq{Email: email, VerifyCode: "WRONG1"}
	if _, err := l.AuthSetPassword(req); err == nil {
		t.Fatal("wrong code accepted")
	}
	req.VerifyCode = "ABCDEF"
	if _, err := l.AuthSetPassword(req); err != nil {
		t.Fatal(err)
	}
}
