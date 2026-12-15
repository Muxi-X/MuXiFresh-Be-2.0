package logic

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"
)

type notFoundLoginUserAuthModel struct {
	model.UserAuthModel
}

func (f *notFoundLoginUserAuthModel) FindOneByEmailAndPassword(ctx context.Context, email, password string) (*model.UserAuth, error) {
	return nil, model.ErrNotFound
}

func TestLoginMapsNotFoundToBusinessError(t *testing.T) {
	l := NewLoginLogic(context.Background(), &svc.ServiceContext{
		UserAuthClient: &notFoundLoginUserAuthModel{},
	})
	_, err := l.Login(&pb.LoginVerifyReq{Email: "missing@example.com", Password: "bad"})
	if err == nil || err.Error() != "email or password is wrong" {
		t.Fatalf("expected stable login business error, got %v", err)
	}
}
