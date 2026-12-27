package logic

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/user/cmd/rpc/user/internal/svc"
	"MuXiFresh-Be-2.0/app/user/cmd/rpc/user/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type profileStore struct {
	model.UserInfoModel
	matched int64
}

func (m profileStore) UpdateProfileByID(context.Context, *model.UserInfo) (*mongo.UpdateResult, error) {
	return &mongo.UpdateResult{MatchedCount: m.matched}, nil
}

func TestSetProfileMatched(t *testing.T) {
	for _, n := range []int64{0, 1} {
		l := NewSetUserInfoLogic(context.Background(), &svc.ServiceContext{UserInfoModel: profileStore{matched: n}})
		_, err := l.SetUserInfo(&pb.SetUserInfoReq{UserId: primitive.NewObjectID().Hex(), Avatar: "https://example.com/p.jpg"})
		if (n == 0 && err != model.ErrNotFound) || (n == 1 && err != nil) {
			t.Fatal(n, err)
		}
	}
}
