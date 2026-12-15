package logic

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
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
	if f.upgraded {
		return true, nil
	}
	return true, nil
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
	}
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{UserAuthClient: authModel})

	resp, err := l.Login(&pb.LoginVerifyReq{Email: "user@example.com", Password: "legacy-pass"})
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

	if _, err := l.Login(&pb.LoginVerifyReq{Email: "user@example.com", Password: "wrong"}); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if authModel.upgradeCalled {
		t.Fatal("wrong password must not update stored hash")
	}
}
