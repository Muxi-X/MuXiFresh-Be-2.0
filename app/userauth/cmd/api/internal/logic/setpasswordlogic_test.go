package logic

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/ctxData"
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
