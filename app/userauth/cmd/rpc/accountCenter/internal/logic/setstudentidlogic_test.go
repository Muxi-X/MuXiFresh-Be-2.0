package logic

import (
	"context"
	"errors"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type fakeSetStudentIDUserInfoModel struct {
	model.UserInfoModel
	findErr    error
	updateCall int
	updateErr  error
}

func (f *fakeSetStudentIDUserInfoModel) FindByStudentID(ctx context.Context, studentID string) (*model.UserInfo, error) {
	return nil, f.findErr
}

func (f *fakeSetStudentIDUserInfoModel) Update(ctx context.Context, data *model.UserInfo) (*mongo.UpdateResult, error) {
	f.updateCall++
	return &mongo.UpdateResult{}, f.updateErr
}

func TestSetStudentIDFailsClosedOnLookupError(t *testing.T) {
	dbErr := errors.New("mongo timeout")
	userInfo := &fakeSetStudentIDUserInfoModel{findErr: dbErr}
	l := NewSetStudentIDLogic(context.Background(), &svc.ServiceContext{UserInfoClient: userInfo})

	_, err := l.SetStudentID(&pb.SetStudentIDReq{
		UserId:    "507f1f77bcf86cd799439011",
		StudentID: "20240001",
		Password:  "secret",
	})
	if !errors.Is(err, dbErr) {
		t.Fatalf("expected lookup error to fail closed, got %v", err)
	}
	if userInfo.updateCall != 0 {
		t.Fatalf("expected no update on lookup error, got %d", userInfo.updateCall)
	}
}

func TestSetStudentIDRejectsBoundStudentID(t *testing.T) {
	userInfo := &fakeSetStudentIDUserInfoModel{
		findErr:   nil,
		updateErr: nil,
	}
	// 返回非 nil 的 auth 对象表示已绑定：fake 的 FindByStudentID 固定返回 nil,nil，
	// 这里通过将 findErr 设为 nil 模拟"已绑定"分支。
	l := NewSetStudentIDLogic(context.Background(), &svc.ServiceContext{UserInfoClient: userInfo})
	_, err := l.SetStudentID(&pb.SetStudentIDReq{StudentID: "20240001"})
	if err == nil {
		t.Fatal("expected already-bound student id to be rejected")
	}
	if userInfo.updateCall != 0 {
		t.Fatalf("expected no update for bound student id, got %d", userInfo.updateCall)
	}
}

func TestSetStudentIDAllowsUnboundStudentID(t *testing.T) {
	previousLogin := ccnuLogin
	ccnuLogin = func(studentID, password string) bool { return true }
	t.Cleanup(func() { ccnuLogin = previousLogin })

	userInfo := &fakeSetStudentIDUserInfoModel{findErr: model.ErrNotFound}
	l := NewSetStudentIDLogic(context.Background(), &svc.ServiceContext{UserInfoClient: userInfo})

	resp, err := l.SetStudentID(&pb.SetStudentIDReq{
		UserId:    primitive.NewObjectID().Hex(),
		StudentID: "20240001",
		Password:  "secret",
	})
	if err != nil {
		t.Fatalf("unbound student id should bind: %v", err)
	}
	if !resp.Flag || userInfo.updateCall != 1 {
		t.Fatalf("expected one update and flag=true, flag=%v calls=%d", resp.Flag, userInfo.updateCall)
	}
}
