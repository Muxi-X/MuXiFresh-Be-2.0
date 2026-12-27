package logic

import (
	"context"
	"errors"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/xerr"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type fakeSetStudentIDUserInfoModel struct {
	model.UserInfoModel
	findErr     error
	updateCall  int
	updateErr   error
	zeroMatched bool
	gotID       primitive.ObjectID
	gotStudent  string
}

func (f *fakeSetStudentIDUserInfoModel) FindByStudentID(ctx context.Context, studentID string) (*model.UserInfo, error) {
	return nil, f.findErr
}

func (f *fakeSetStudentIDUserInfoModel) UpdateStudentIDByID(ctx context.Context, id primitive.ObjectID, studentID string) (*mongo.UpdateResult, error) {
	f.updateCall++
	f.gotID = id
	f.gotStudent = studentID
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	if f.zeroMatched {
		return &mongo.UpdateResult{MatchedCount: 0}, nil
	}
	return &mongo.UpdateResult{MatchedCount: 1}, nil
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
	ccnuLogin = func(ctx context.Context, studentID, password string) (bool, error) { return true, nil }
	t.Cleanup(func() { ccnuLogin = previousLogin })

	userInfo := &fakeSetStudentIDUserInfoModel{findErr: model.ErrNotFound}
	l := NewSetStudentIDLogic(context.Background(), &svc.ServiceContext{UserInfoClient: userInfo})
	uid := primitive.NewObjectID()

	resp, err := l.SetStudentID(&pb.SetStudentIDReq{
		UserId:    uid.Hex(),
		StudentID: "20240001",
		Password:  "secret",
	})
	if err != nil {
		t.Fatalf("unbound student id should bind: %v", err)
	}
	if !resp.Flag || userInfo.updateCall != 1 {
		t.Fatalf("expected one update and flag=true, flag=%v calls=%d", resp.Flag, userInfo.updateCall)
	}
	if userInfo.gotID != uid || userInfo.gotStudent != "20240001" {
		t.Fatalf("unexpected targeted update args id=%v student=%q", userInfo.gotID, userInfo.gotStudent)
	}
}

func TestSetStudentIDMapsDuplicateKeyToAlreadyBound(t *testing.T) {
	previousLogin := ccnuLogin
	ccnuLogin = func(ctx context.Context, studentID, password string) (bool, error) { return true, nil }
	t.Cleanup(func() { ccnuLogin = previousLogin })

	dupErr := mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 11000}}}
	userInfo := &fakeSetStudentIDUserInfoModel{findErr: model.ErrNotFound, updateErr: dupErr}
	l := NewSetStudentIDLogic(context.Background(), &svc.ServiceContext{UserInfoClient: userInfo})

	_, err := l.SetStudentID(&pb.SetStudentIDReq{
		UserId:    primitive.NewObjectID().Hex(),
		StudentID: "20240001",
		Password:  "secret",
	})
	if err == nil || err.Error() != "the student_id  already bind" {
		t.Fatalf("expected already-bound error on duplicate key, got %v", err)
	}
}

func TestSetStudentIDRejectsMissingUser(t *testing.T) {
	previousLogin := ccnuLogin
	ccnuLogin = func(ctx context.Context, studentID, password string) (bool, error) { return true, nil }
	t.Cleanup(func() { ccnuLogin = previousLogin })

	userInfo := &fakeSetStudentIDUserInfoModel{findErr: model.ErrNotFound, zeroMatched: true}
	l := NewSetStudentIDLogic(context.Background(), &svc.ServiceContext{UserInfoClient: userInfo})

	_, err := l.SetStudentID(&pb.SetStudentIDReq{
		UserId:    primitive.NewObjectID().Hex(),
		StudentID: "20240001",
		Password:  "secret",
	})
	if err == nil || err.Error() != "user not found" {
		t.Fatalf("expected user not found when matched=0, got %v", err)
	}
}

func TestSetStudentIDMapsCASInfraError(t *testing.T) {
	previousLogin := ccnuLogin
	ccnuLogin = func(ctx context.Context, studentID, password string) (bool, error) {
		return false, errors.New("dial tcp: timeout")
	}
	t.Cleanup(func() { ccnuLogin = previousLogin })

	userInfo := &fakeSetStudentIDUserInfoModel{findErr: model.ErrNotFound}
	l := NewSetStudentIDLogic(context.Background(), &svc.ServiceContext{UserInfoClient: userInfo})
	_, err := l.SetStudentID(&pb.SetStudentIDReq{
		UserId:    primitive.NewObjectID().Hex(),
		StudentID: "20240001",
		Password:  "secret",
	})
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrMsg() != "认证服务繁忙，请稍后重试" {
		t.Fatalf("expected stable CAS failure message, got %v", err)
	}
	if userInfo.updateCall != 0 {
		t.Fatalf("CAS failure must not update userinfo, got %d", userInfo.updateCall)
	}
}
