package logic

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/tool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSetPasswordUsesV2Plaintext(t *testing.T) {
	client := &fakeAccountCenter{}
	l := NewSetPasswordLogic(context.Background(), registerServiceContext(client))
	ctx := context.WithValue(context.Background(), ctxData.CtxKeyJwtEmail, "user@example.com")
	l.ctx = ctx
	resp, err := l.SetPassword(&types.SetPasswordReq{Password: "pw"})
	if err != nil || !resp.Flag {
		t.Fatalf("set password failed: resp=%v err=%v", resp, err)
	}
	if client.setPasswordV2Calls != 1 || client.setPasswordCalled != 0 {
		t.Fatalf("expected SetPasswordV2 only, v2=%d legacy=%d", client.setPasswordV2Calls, client.setPasswordCalled)
	}
	if client.lastSetPassV2 != "pw" {
		t.Fatalf("SetPasswordV2 must receive plaintext, got %q", client.lastSetPassV2)
	}
}

func TestSetPasswordFallsBackToLegacyMD5(t *testing.T) {
	client := &fakeAccountCenter{setPasswordV2Err: status.Error(codes.Unimplemented, "unknown method")}
	l := NewSetPasswordLogic(context.Background(), registerServiceContext(client))
	l.ctx = context.WithValue(context.Background(), ctxData.CtxKeyJwtEmail, "user@example.com")
	if _, err := l.SetPassword(&types.SetPasswordReq{Password: "pw"}); err != nil {
		t.Fatalf("legacy set password fallback failed: %v", err)
	}
	if client.setPasswordCalled != 1 || client.lastSetPass != tool.EncryptedPasswordMD5("pw") {
		t.Fatalf("legacy SetPassword must receive MD5 digest, calls=%d pass=%q", client.setPasswordCalled, client.lastSetPass)
	}
}

func TestSetPasswordDoesNotFallbackOnAmbiguousV2Error(t *testing.T) {
	for _, code := range []codes.Code{codes.DeadlineExceeded, codes.DataLoss, codes.Unavailable} {
		t.Run(code.String(), func(t *testing.T) {
			client := &fakeAccountCenter{setPasswordV2Err: status.Error(code, "ambiguous failure")}
			l := NewSetPasswordLogic(context.Background(), registerServiceContext(client))
			l.ctx = context.WithValue(context.Background(), ctxData.CtxKeyJwtEmail, "user@example.com")
			if _, err := l.SetPassword(&types.SetPasswordReq{Password: "pw"}); err == nil {
				t.Fatal("expected ambiguous SetPasswordV2 error to surface")
			}
			if client.setPasswordCalled != 0 {
				t.Fatalf("must not fallback to legacy SetPassword on %s, calls=%d", code, client.setPasswordCalled)
			}
		})
	}
}
