package logic

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"

	"go.mongodb.org/mongo-driver/mongo"
)

type fakeSetPasswordAuthModel struct {
	model.UserAuthModel
	updated     *model.UserAuth
	zeroMatched bool
}

func (f *fakeSetPasswordAuthModel) UpdateByEmail(ctx context.Context, data *model.UserAuth) (*mongo.UpdateResult, error) {
	f.updated = data
	if f.zeroMatched {
		return &mongo.UpdateResult{MatchedCount: 0}, nil
	}
	return &mongo.UpdateResult{MatchedCount: 1}, nil
}

func TestSetPasswordV2HashesPlaintext(t *testing.T) {
	m := &fakeSetPasswordAuthModel{}
	l := NewSetPasswordLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	resp, err := l.SetPasswordV2(&pb.SetPasswordReq{Email: "USER@Example.com", Password: "plain-pass"})
	if err != nil || !resp.Flag {
		t.Fatalf("set password v2 failed: resp=%v err=%v", resp, err)
	}
	if m.updated.Email != "USER@example.com" {
		t.Fatalf("email domain must be normalized, got %q", m.updated.Email)
	}
	match, needsUpgrade, err := tool.VerifyPassword(m.updated.Password, "plain-pass")
	if err != nil || !match || needsUpgrade {
		t.Fatalf("expected bcrypt hash, got match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}
}

func TestLegacySetPasswordStoresProvidedDigest(t *testing.T) {
	m := &fakeSetPasswordAuthModel{}
	l := NewSetPasswordLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	const digest = "5f4dcc3b5aa765d61d8327deb882cf99"
	resp, err := l.SetPassword(&pb.SetPasswordReq{Email: "user@example.com", Password: digest})
	if err != nil || !resp.Flag {
		t.Fatalf("legacy set password failed: resp=%v err=%v", resp, err)
	}
	if m.updated.Password != digest {
		t.Fatalf("legacy method must store provided digest unchanged, got %q", m.updated.Password)
	}
}

func TestSetPasswordRejectsMissingUser(t *testing.T) {
	m := &fakeSetPasswordAuthModel{zeroMatched: true}
	l := NewSetPasswordLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	for name, call := range map[string]func() (*pb.SetPasswordResp, error){
		"legacy": func() (*pb.SetPasswordResp, error) {
			return l.SetPassword(&pb.SetPasswordReq{Email: "none@example.com", Password: "d"})
		},
		"v2": func() (*pb.SetPasswordResp, error) {
			return l.SetPasswordV2(&pb.SetPasswordReq{Email: "none@example.com", Password: "p"})
		},
	} {
		if _, err := call(); err == nil || err.Error() != "user not found" {
			t.Fatalf("%s: expected user not found when MatchedCount=0, got %v", name, err)
		}
	}
}
