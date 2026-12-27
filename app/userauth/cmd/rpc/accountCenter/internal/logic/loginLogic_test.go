package logic

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

type compatLoginUserAuthModel struct {
	model.UserAuthModel
	auth *model.UserAuth
	err  error
}

func (f *compatLoginUserAuthModel) FindOneByEmail(ctx context.Context, email string) (*model.UserAuth, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.auth, nil
}

func TestLoginAcceptsLegacyMD5AndBcrypt(t *testing.T) {
	uid := primitive.NewObjectID()
	bcryptHash, err := tool.HashPassword("new-pass")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	legacySum := md5.Sum([]byte("old-pass"))
	cases := []struct {
		name     string
		stored   string
		password string
	}{
		{"legacy-md5", hex.EncodeToString(legacySum[:]), "old-pass"},
		{"bcrypt", bcryptHash, "new-pass"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &compatLoginUserAuthModel{auth: &model.UserAuth{
				Email:      "user@example.com",
				Password:   tc.stored,
				UserInfoID: uid,
			}}
			l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
			resp, err := l.LoginV2(&pb.LoginVerifyReq{Email: "user@example.com", Password: tc.password})
			if err != nil {
				t.Fatalf("login failed: %v", err)
			}
			if resp.ID != uid.String()[10:34] {
				t.Fatalf("unexpected user id: %q", resp.ID)
			}
		})
	}
}

func TestLoginRejectsWrongPasswordForCompat(t *testing.T) {
	legacySum := md5.Sum([]byte("old-pass"))
	m := &compatLoginUserAuthModel{auth: &model.UserAuth{
		Email:      "user@example.com",
		Password:   hex.EncodeToString(legacySum[:]),
		UserInfoID: primitive.NewObjectID(),
	}}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	if _, err := l.LoginV2(&pb.LoginVerifyReq{Email: "user@example.com", Password: "wrong"}); err == nil || err.Error() != "email or password is wrong" {
		t.Fatalf("expected stable login business error, got %v", err)
	}
}

func TestLegacyLoginAcceptsRawMD5Digest(t *testing.T) {
	uid := primitive.NewObjectID()
	sum := md5.Sum([]byte("old-pass"))
	digest := hex.EncodeToString(sum[:])
	m := &compatLoginUserAuthModel{auth: &model.UserAuth{
		Email:      "user@example.com",
		Password:   digest,
		UserInfoID: uid,
	}}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	resp, err := l.Login(&pb.LoginVerifyReq{Email: "user@example.com", Password: digest})
	if err != nil {
		t.Fatalf("legacy login failed: %v", err)
	}
	if resp.ID != uid.String()[10:34] {
		t.Fatalf("unexpected user id: %q", resp.ID)
	}
}

func TestLegacyLoginRejectsPlaintextPassword(t *testing.T) {
	sum := md5.Sum([]byte("old-pass"))
	m := &compatLoginUserAuthModel{auth: &model.UserAuth{
		Email:      "user@example.com",
		Password:   hex.EncodeToString(sum[:]),
		UserInfoID: primitive.NewObjectID(),
	}}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	if _, err := l.Login(&pb.LoginVerifyReq{Email: "user@example.com", Password: "old-pass"}); err == nil || err.Error() != "email or password is wrong" {
		t.Fatalf("expected stable login business error for plaintext on legacy method, got %v", err)
	}
}
