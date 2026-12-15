package logic

import (
	"context"
	"errors"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/app/userauth/model"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

type fakeRegisterUserInfoModel struct {
	model.UserInfoModel
	insertFn func(ctx context.Context, data *model.UserInfo) error
	deleteFn func(ctx context.Context, id string) (int64, error)
}

func (f *fakeRegisterUserInfoModel) Insert(ctx context.Context, data *model.UserInfo) error {
	return f.insertFn(ctx, data)
}

func (f *fakeRegisterUserInfoModel) Delete(ctx context.Context, id string) (int64, error) {
	return f.deleteFn(ctx, id)
}

type fakeRegisterUserAuthModel struct {
	model.UserAuthModel
	insertFn func(ctx context.Context, data *model.UserAuth) error
}

func (f *fakeRegisterUserAuthModel) Insert(ctx context.Context, data *model.UserAuth) error {
	return f.insertFn(ctx, data)
}

func TestRegister_RollsBackUserInfoOnUserAuthFail(t *testing.T) {
	// UserAuth 写入失败时应回滚已插入的 userinfo（补偿删除，ID 一致）
	var insertedID, deletedID string
	userInfoClient := &fakeRegisterUserInfoModel{
		insertFn: func(ctx context.Context, data *model.UserInfo) error {
			data.ID = primitive.NewObjectID()
			insertedID = data.ID.Hex()
			return nil
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			deletedID = id
			return 1, nil
		},
	}
	authErr := errors.New("mongo down")
	userAuthClient := &fakeRegisterUserAuthModel{
		insertFn: func(ctx context.Context, data *model.UserAuth) error {
			return authErr
		},
	}
	svcCtx := &svc.ServiceContext{
		Config: config.Config{
			DefaultUserInfo: struct {
				Avatar   string
				NickName string
			}{Avatar: "a", NickName: "n"},
		},
		UserInfoClient: userInfoClient,
		UserAuthClient: userAuthClient,
	}
	l := NewRegisterLogic(context.Background(), svcCtx)

	_, err := l.Register(&pb.RegisterDataReq{Email: "x@x.com", Password: "p"})
	if err != authErr {
		t.Fatalf("expected UserAuth error propagated, got: %v", err)
	}
	if insertedID == "" {
		t.Fatal("userinfo should have been inserted")
	}
	if deletedID != insertedID {
		t.Fatalf("rollback should delete the inserted userinfo, inserted=%q deleted=%q", insertedID, deletedID)
	}
}

func TestRegister_UserAuthFailDeleteFail(t *testing.T) {
	// 补偿删除也失败时：仍返回原始 UserAuth 错误（删除失败仅记日志，不吞 err）
	var deleteCalled bool
	userInfoClient := &fakeRegisterUserInfoModel{
		insertFn: func(ctx context.Context, data *model.UserInfo) error {
			data.ID = primitive.NewObjectID()
			return nil
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			deleteCalled = true
			return 0, errors.New("delete failed")
		},
	}
	authErr := errors.New("mongo down")
	userAuthClient := &fakeRegisterUserAuthModel{
		insertFn: func(ctx context.Context, data *model.UserAuth) error {
			return authErr
		},
	}
	svcCtx := &svc.ServiceContext{
		Config: config.Config{
			DefaultUserInfo: struct {
				Avatar   string
				NickName string
			}{Avatar: "a", NickName: "n"},
		},
		UserInfoClient: userInfoClient,
		UserAuthClient: userAuthClient,
	}
	l := NewRegisterLogic(context.Background(), svcCtx)

	_, err := l.Register(&pb.RegisterDataReq{Email: "y@y.com", Password: "p"})
	if err != authErr {
		t.Fatalf("original UserAuth error should be propagated even if rollback delete fails, got: %v", err)
	}
	if !deleteCalled {
		t.Fatal("rollback delete should have been attempted")
	}
}

func TestRegister_HashFailureLeavesNoUserInfo(t *testing.T) {
	// 密码超过 bcrypt 上限时必须在首次写库前失败，不能留下只有 userinfo 的孤儿账号。
	inserted := 0
	deleted := 0
	svcCtx := &svc.ServiceContext{
		Config: config.Config{},
		UserInfoClient: &fakeRegisterUserInfoModel{
			insertFn: func(ctx context.Context, data *model.UserInfo) error {
				inserted++
				data.ID = primitive.NewObjectID()
				return nil
			},
			deleteFn: func(ctx context.Context, id string) (int64, error) {
				deleted++
				return 1, nil
			},
		},
		UserAuthClient: &fakeRegisterUserAuthModel{
			insertFn: func(ctx context.Context, data *model.UserAuth) error {
				t.Fatal("userauth insert must not be reached")
				return nil
			},
		},
	}
	l := NewRegisterLogic(context.Background(), svcCtx)

	if _, err := l.Register(&pb.RegisterDataReq{Email: "long@example.com", Password: strings.Repeat("a", 73)}); err == nil {
		t.Fatal("expected password hash failure")
	}
	if inserted != 0 || deleted != 0 {
		t.Fatalf("hash failure must not touch storage, inserted=%d deleted=%d", inserted, deleted)
	}
}

func TestRegister_RollbackUsesIndependentContext(t *testing.T) {
	// 请求上下文已取消时，补偿删除仍需使用独立超时上下文执行。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var deleteCtxErr error
	var deletedID string
	userInfoClient := &fakeRegisterUserInfoModel{
		insertFn: func(ctx context.Context, data *model.UserInfo) error {
			data.ID = primitive.NewObjectID()
			return nil
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			deleteCtxErr = ctx.Err()
			deletedID = id
			return 1, nil
		},
	}
	authErr := errors.New("mongo down")
	svcCtx := &svc.ServiceContext{
		Config:         config.Config{},
		UserInfoClient: userInfoClient,
		UserAuthClient: &fakeRegisterUserAuthModel{
			insertFn: func(ctx context.Context, data *model.UserAuth) error { return authErr },
		},
	}
	l := NewRegisterLogic(ctx, svcCtx)

	if _, err := l.Register(&pb.RegisterDataReq{Email: "cancel@example.com", Password: "p"}); err != authErr {
		t.Fatalf("expected auth error, got %v", err)
	}
	if deleteCtxErr != nil {
		t.Fatalf("rollback context must not be canceled: %v", deleteCtxErr)
	}
	if deletedID == "" {
		t.Fatal("rollback should attempt deletion")
	}
}

func TestRegister_SuccessNoRollback(t *testing.T) {
	// UserAuth 成功时：不触发 Delete，返回正常 ID
	var deleteCalled bool
	userInfoClient := &fakeRegisterUserInfoModel{
		insertFn: func(ctx context.Context, data *model.UserInfo) error {
			data.ID = primitive.NewObjectID()
			return nil
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			deleteCalled = true
			return 1, nil
		},
	}
	userAuthClient := &fakeRegisterUserAuthModel{
		insertFn: func(ctx context.Context, data *model.UserAuth) error {
			return nil
		},
	}
	svcCtx := &svc.ServiceContext{
		Config: config.Config{
			DefaultUserInfo: struct {
				Avatar   string
				NickName string
			}{Avatar: "a", NickName: "n"},
		},
		UserInfoClient: userInfoClient,
		UserAuthClient: userAuthClient,
	}
	l := NewRegisterLogic(context.Background(), svcCtx)

	resp, err := l.Register(&pb.RegisterDataReq{Email: "z@z.com", Password: "p"})
	if err != nil {
		t.Fatalf("successful register should not error, got: %v", err)
	}
	if deleteCalled {
		t.Fatal("rollback delete should NOT be called on success")
	}
	if resp == nil || resp.ID == "" {
		t.Fatal("successful register should return userinfo ID")
	}
}
