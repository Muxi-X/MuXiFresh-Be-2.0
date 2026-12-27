package logic

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type fakeLoginUserAuthModel struct {
	model.UserAuthModel
	auth     *model.UserAuth
	updated  *model.UserAuth
	findErr  error
	updateFn func(ctx context.Context, data *model.UserAuth) (*mongo.UpdateResult, error)

	upgradeCalled bool
	upgraded      bool
	upgradeErr    error
	oldPassword   string
	newPassword   string
}

func (f *fakeLoginUserAuthModel) FindOneByEmail(ctx context.Context, email string) (*model.UserAuth, error) {
	if f.findErr != nil {
		return nil, f.findErr
	}
	return f.auth, nil
}

func (f *fakeLoginUserAuthModel) UpgradePasswordIfMatch(ctx context.Context, email, oldPassword, newPassword string) (bool, error) {
	f.upgradeCalled = true
	f.oldPassword = oldPassword
	f.newPassword = newPassword
	if f.upgradeErr != nil {
		return false, f.upgradeErr
	}
	return f.upgraded, nil
}

func (f *fakeLoginUserAuthModel) UpdateByEmail(ctx context.Context, data *model.UserAuth) (*mongo.UpdateResult, error) {
	f.updated = data
	if f.updateFn != nil {
		return f.updateFn(ctx, data)
	}
	return &mongo.UpdateResult{}, nil
}

func TestLoginUpgradesLegacyMD5Password(t *testing.T) {
	uid := primitive.NewObjectID()
	sum := md5.Sum([]byte("legacy-pass"))
	authModel := &fakeLoginUserAuthModel{
		auth: &model.UserAuth{
			Email:      "user@example.com",
			Password:   hex.EncodeToString(sum[:]),
			UserInfoID: uid,
		},
		upgraded: true,
	}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: authModel})

	resp, err := l.LoginV2(&pb.LoginVerifyReq{Email: "user@example.com", Password: "legacy-pass"})
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	if resp.ID != uid.String()[10:34] {
		t.Fatalf("unexpected user id: %q", resp.ID)
	}
	if !authModel.upgradeCalled {
		t.Fatal("expected legacy MD5 password to be upgraded")
	}
	match, needsUpgrade, err := tool.VerifyPassword(authModel.newPassword, "legacy-pass")
	if err != nil || !match || needsUpgrade {
		t.Fatalf("expected upgraded bcrypt hash, got match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}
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
			m := &fakeLoginUserAuthModel{auth: &model.UserAuth{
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

func TestLoginAllowsLegacyPasswordOverBcryptLimit(t *testing.T) {
	password := strings.Repeat("中", 25) // 75 bytes
	sum := md5.Sum([]byte(password))
	uid := primitive.NewObjectID()
	authModel := &fakeLoginUserAuthModel{
		auth: &model.UserAuth{
			Email:      "user@example.com",
			Password:   hex.EncodeToString(sum[:]),
			UserInfoID: uid,
		},
	}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: authModel})

	resp, err := l.LoginV2(&pb.LoginVerifyReq{Email: "user@example.com", Password: password})
	if err != nil {
		t.Fatalf("legacy long password should login, got: %v", err)
	}
	if resp.ID != uid.String()[10:34] {
		t.Fatalf("unexpected user id: %q", resp.ID)
	}
	if authModel.upgradeCalled {
		t.Fatal("password over bcrypt limit must skip hash upgrade")
	}
}

func TestLoginSucceedsWhenUpgradeCASMisses(t *testing.T) {
	sum := md5.Sum([]byte("legacy-pass"))
	uid := primitive.NewObjectID()
	authModel := &fakeLoginUserAuthModel{
		auth: &model.UserAuth{
			Email:      "user@example.com",
			Password:   hex.EncodeToString(sum[:]),
			UserInfoID: uid,
		},
		upgraded: false,
	}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: authModel})

	resp, err := l.LoginV2(&pb.LoginVerifyReq{Email: "user@example.com", Password: "legacy-pass"})
	if err != nil {
		t.Fatalf("login should succeed even if upgrade CAS misses: %v", err)
	}
	if resp.ID != uid.String()[10:34] {
		t.Fatalf("unexpected user id: %q", resp.ID)
	}
	if !authModel.upgradeCalled {
		t.Fatal("expected upgrade to be attempted")
	}
}

func TestLoginRejectsWrongPassword(t *testing.T) {
	sum := md5.Sum([]byte("legacy-pass"))
	authModel := &fakeLoginUserAuthModel{
		auth: &model.UserAuth{
			Email:      "user@example.com",
			Password:   hex.EncodeToString(sum[:]),
			UserInfoID: primitive.NewObjectID(),
		},
	}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: authModel})

	if _, err := l.LoginV2(&pb.LoginVerifyReq{Email: "user@example.com", Password: "wrong"}); err == nil || err.Error() != "email or password is wrong" {
		t.Fatalf("expected stable login business error, got %v", err)
	}
	if authModel.upgradeCalled {
		t.Fatal("wrong password must not update stored hash")
	}
}

func TestLoginNotFoundReturnsStableBusinessError(t *testing.T) {
	m := &fakeLoginUserAuthModel{findErr: model.ErrNotFound}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	if _, err := l.LoginV2(&pb.LoginVerifyReq{Email: "missing@example.com", Password: "pw"}); err == nil || err.Error() != "email or password is wrong" {
		t.Fatalf("expected stable login business error, got %v", err)
	}
}

func TestLegacyLoginAcceptsRawMD5Digest(t *testing.T) {
	uid := primitive.NewObjectID()
	sum := md5.Sum([]byte("old-pass"))
	digest := hex.EncodeToString(sum[:])
	m := &fakeLoginUserAuthModel{auth: &model.UserAuth{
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
	m := &fakeLoginUserAuthModel{auth: &model.UserAuth{
		Email:      "user@example.com",
		Password:   hex.EncodeToString(sum[:]),
		UserInfoID: primitive.NewObjectID(),
	}}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: m})
	if _, err := l.Login(&pb.LoginVerifyReq{Email: "user@example.com", Password: "old-pass"}); err == nil || err.Error() != "email or password is wrong" {
		t.Fatalf("expected stable login business error for plaintext on legacy method, got %v", err)
	}
}
