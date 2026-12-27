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
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type fakeRegisterUserInfoModel struct {
	model.UserInfoModel
	insertFn    func(ctx context.Context, data *model.UserInfo) error
	deleteFn    func(ctx context.Context, id string) (int64, error)
	findByEmail func(ctx context.Context, email string) (*model.UserInfo, error)
}

func (f *fakeRegisterUserInfoModel) Insert(ctx context.Context, data *model.UserInfo) error {
	return f.insertFn(ctx, data)
}

func (f *fakeRegisterUserInfoModel) Delete(ctx context.Context, id string) (int64, error) {
	return f.deleteFn(ctx, id)
}

func (f *fakeRegisterUserInfoModel) FindByEmail(ctx context.Context, email string) (*model.UserInfo, error) {
	if f.findByEmail != nil {
		return f.findByEmail(ctx, email)
	}
	return nil, model.ErrNotFound
}

type fakeRegisterUserAuthModel struct {
	model.UserAuthModel
	insertFn func(ctx context.Context, data *model.UserAuth) error
	findFn   func(ctx context.Context, userInfoID primitive.ObjectID) (*model.UserAuth, error)
	deleteFn func(ctx context.Context, id string) (int64, error)
}

func (f *fakeRegisterUserAuthModel) Insert(ctx context.Context, data *model.UserAuth) error {
	return f.insertFn(ctx, data)
}

func (f *fakeRegisterUserAuthModel) FindOneByUserId(ctx context.Context, userInfoID primitive.ObjectID) (*model.UserAuth, error) {
	if f.findFn != nil {
		return f.findFn(ctx, userInfoID)
	}
	return nil, model.ErrNotFound
}

func (f *fakeRegisterUserAuthModel) Delete(ctx context.Context, id string) (int64, error) {
	if f.deleteFn != nil {
		return f.deleteFn(ctx, id)
	}
	return 1, nil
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

	if _, err := l.RegisterV2(&pb.RegisterDataReq{Email: "long@example.com", Password: strings.Repeat("a", 73)}); err == nil {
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

func TestRegisterV2StoresBcryptHash(t *testing.T) {
	var stored *model.UserAuth
	svcCtx := &svc.ServiceContext{
		Config: config.Config{},
		UserInfoClient: &fakeRegisterUserInfoModel{
			insertFn: func(ctx context.Context, data *model.UserInfo) error {
				data.ID = primitive.NewObjectID()
				return nil
			},
			deleteFn: func(ctx context.Context, id string) (int64, error) { return 1, nil },
		},
		UserAuthClient: &fakeRegisterUserAuthModel{
			insertFn: func(ctx context.Context, data *model.UserAuth) error {
				stored = data
				return nil
			},
		},
	}
	l := NewRegisterLogic(context.Background(), svcCtx)
	if _, err := l.RegisterV2(&pb.RegisterDataReq{Email: "v2@example.com", Password: "plain-pass"}); err != nil {
		t.Fatalf("register v2 failed: %v", err)
	}
	if stored == nil {
		t.Fatal("expected userauth insert")
	}
	match, needsUpgrade, err := tool.VerifyPassword(stored.Password, "plain-pass")
	if err != nil || !match || needsUpgrade {
		t.Fatalf("expected stored bcrypt hash, got match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}
}

func TestLegacyRegisterStoresProvidedDigestUnchanged(t *testing.T) {
	var stored *model.UserAuth
	const digest = "5f4dcc3b5aa765d61d8327deb882cf99"
	svcCtx := &svc.ServiceContext{
		Config: config.Config{},
		UserInfoClient: &fakeRegisterUserInfoModel{
			insertFn: func(ctx context.Context, data *model.UserInfo) error {
				data.ID = primitive.NewObjectID()
				return nil
			},
			deleteFn: func(ctx context.Context, id string) (int64, error) { return 1, nil },
		},
		UserAuthClient: &fakeRegisterUserAuthModel{
			insertFn: func(ctx context.Context, data *model.UserAuth) error {
				stored = data
				return nil
			},
		},
	}
	l := NewRegisterLogic(context.Background(), svcCtx)
	if _, err := l.Register(&pb.RegisterDataReq{Email: "legacy@example.com", Password: digest}); err != nil {
		t.Fatalf("legacy register failed: %v", err)
	}
	if stored == nil || stored.Password != digest {
		t.Fatalf("legacy register must store provided digest unchanged, got %v", stored)
	}
}

func TestRegisterV2RecoversWhenUserAuthCommittedButReturnedError(t *testing.T) {
	authErr := errors.New("connection reset")
	authID := primitive.NewObjectID()
	var userInfoID primitive.ObjectID
	userInfoDeleted := false
	userInfoClient := &fakeRegisterUserInfoModel{
		insertFn: func(ctx context.Context, data *model.UserInfo) error {
			data.ID = primitive.NewObjectID()
			userInfoID = data.ID
			return nil
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			userInfoDeleted = true
			return 1, nil
		},
	}
	userAuthClient := &fakeRegisterUserAuthModel{
		insertFn: func(ctx context.Context, data *model.UserAuth) error { return authErr },
		findFn: func(ctx context.Context, id primitive.ObjectID) (*model.UserAuth, error) {
			if id != userInfoID {
				t.Fatalf("unexpected lookup userInfoID %v", id)
			}
			return &model.UserAuth{ID: authID, UserInfoID: userInfoID}, nil
		},
	}
	svcCtx := &svc.ServiceContext{Config: config.Config{}, UserInfoClient: userInfoClient, UserAuthClient: userAuthClient}
	l := NewRegisterLogic(context.Background(), svcCtx)

	resp, err := l.RegisterV2(&pb.RegisterDataReq{Email: "uncertain@example.com", Password: "p"})
	if err != nil {
		t.Fatalf("committed userauth should recover as success, got %v", err)
	}
	if resp == nil || resp.ID == "" {
		t.Fatal("expected registered user id")
	}
	if userInfoDeleted {
		t.Fatal("recovered registration must not delete userinfo")
	}
}

func TestRegisterV2RetriesUserAuthInsertAfterUncertainError(t *testing.T) {
	authErr := errors.New("connection reset")
	attempts := 0
	var userInfoID primitive.ObjectID
	userInfoDeleted := false
	userInfoClient := &fakeRegisterUserInfoModel{
		insertFn: func(ctx context.Context, data *model.UserInfo) error {
			data.ID = primitive.NewObjectID()
			userInfoID = data.ID
			return nil
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			userInfoDeleted = true
			return 1, nil
		},
	}
	userAuthClient := &fakeRegisterUserAuthModel{
		insertFn: func(ctx context.Context, data *model.UserAuth) error {
			attempts++
			if attempts == 1 {
				return authErr
			}
			if data.UserInfoID != userInfoID {
				t.Fatalf("retry userInfoID mismatch: got %v want %v", data.UserInfoID, userInfoID)
			}
			return nil
		},
	}
	svcCtx := &svc.ServiceContext{Config: config.Config{}, UserInfoClient: userInfoClient, UserAuthClient: userAuthClient}
	l := NewRegisterLogic(context.Background(), svcCtx)

	if _, err := l.RegisterV2(&pb.RegisterDataReq{Email: "retry@example.com", Password: "p"}); err != nil {
		t.Fatalf("retry insert should recover registration, got %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected two insert attempts, got %d", attempts)
	}
	if userInfoDeleted {
		t.Fatal("recovered registration must not delete userinfo")
	}
}

func TestRegisterV2KeepsUserInfoWhenUserAuthLookupFails(t *testing.T) {
	authErr := errors.New("connection reset")
	lookupErr := errors.New("mongo timeout")
	userInfoDeleted := false
	userAuthDeleted := false
	userInfoClient := &fakeRegisterUserInfoModel{
		insertFn: func(ctx context.Context, data *model.UserInfo) error {
			data.ID = primitive.NewObjectID()
			return nil
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			userInfoDeleted = true
			return 1, nil
		},
	}
	userAuthClient := &fakeRegisterUserAuthModel{
		insertFn: func(ctx context.Context, data *model.UserAuth) error { return authErr },
		findFn: func(ctx context.Context, id primitive.ObjectID) (*model.UserAuth, error) {
			return nil, lookupErr
		},
		deleteFn: func(ctx context.Context, id string) (int64, error) {
			userAuthDeleted = true
			return 1, nil
		},
	}
	svcCtx := &svc.ServiceContext{Config: config.Config{}, UserInfoClient: userInfoClient, UserAuthClient: userAuthClient}
	l := NewRegisterLogic(context.Background(), svcCtx)

	_, err := l.RegisterV2(&pb.RegisterDataReq{Email: "lookupfail@example.com", Password: "p"})
	if err != authErr {
		t.Fatalf("expected original error, got %v", err)
	}
	if userInfoDeleted || userAuthDeleted {
		t.Fatalf("must not delete on uncertain lookup, userinfo=%v userauth=%v", userInfoDeleted, userAuthDeleted)
	}
}

func TestRegisterV2ResumesOrphanUserInfo(t *testing.T) {
	dupErr := mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 11000}}}
	existingID := primitive.NewObjectID()
	var stored *model.UserAuth
	svcCtx := &svc.ServiceContext{
		Config: config.Config{},
		UserInfoClient: &fakeRegisterUserInfoModel{
			insertFn: func(ctx context.Context, data *model.UserInfo) error { return dupErr },
			findByEmail: func(ctx context.Context, email string) (*model.UserInfo, error) {
				return &model.UserInfo{ID: existingID, Email: email}, nil
			},
			deleteFn: func(ctx context.Context, id string) (int64, error) { return 0, nil },
		},
		UserAuthClient: &fakeRegisterUserAuthModel{
			findFn: func(ctx context.Context, id primitive.ObjectID) (*model.UserAuth, error) {
				if id != existingID {
					t.Fatalf("unexpected userInfoID %v", id)
				}
				return nil, model.ErrNotFound
			},
			insertFn: func(ctx context.Context, data *model.UserAuth) error {
				stored = data
				return nil
			},
		},
	}
	l := NewRegisterLogic(context.Background(), svcCtx)
	resp, err := l.RegisterV2(&pb.RegisterDataReq{Email: "orphan@example.com", Password: "new-pass"})
	if err != nil {
		t.Fatalf("orphan userinfo should resume registration, got %v", err)
	}
	if resp == nil || resp.ID != existingID.String()[10:34] {
		t.Fatalf("unexpected resumed response: %v", resp)
	}
	if stored == nil || stored.UserInfoID != existingID {
		t.Fatalf("expected userauth insert bound to existing userinfo, got %+v", stored)
	}
	match, needsUpgrade, err := tool.VerifyPassword(stored.Password, "new-pass")
	if err != nil || !match || needsUpgrade {
		t.Fatalf("expected bcrypt hash on resumed registration, match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}
}

func TestRegisterV2DoesNotResumeWhenUserAuthExists(t *testing.T) {
	dupErr := mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 11000}}}
	existingID := primitive.NewObjectID()
	authInserted := false
	svcCtx := &svc.ServiceContext{
		Config: config.Config{},
		UserInfoClient: &fakeRegisterUserInfoModel{
			insertFn: func(ctx context.Context, data *model.UserInfo) error { return dupErr },
			findByEmail: func(ctx context.Context, email string) (*model.UserInfo, error) {
				return &model.UserInfo{ID: existingID, Email: email}, nil
			},
			deleteFn: func(ctx context.Context, id string) (int64, error) { return 0, nil },
		},
		UserAuthClient: &fakeRegisterUserAuthModel{
			findFn: func(ctx context.Context, id primitive.ObjectID) (*model.UserAuth, error) {
				return &model.UserAuth{ID: primitive.NewObjectID(), UserInfoID: existingID}, nil
			},
			insertFn: func(ctx context.Context, data *model.UserAuth) error {
				authInserted = true
				return nil
			},
		},
	}
	l := NewRegisterLogic(context.Background(), svcCtx)
	_, err := l.RegisterV2(&pb.RegisterDataReq{Email: "registered@example.com", Password: "p"})
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.EMAIL_REGISTERED_ERROR {
		t.Fatalf("expected EMAIL_REGISTERED_ERROR, got %v", err)
	}
	if authInserted {
		t.Fatal("must not insert duplicate userauth for existing account")
	}
}

func TestRegisterV2ResumeDuplicateInsertReturnsRegistered(t *testing.T) {
	dupErr := mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 11000}}}
	existingID := primitive.NewObjectID()
	svcCtx := &svc.ServiceContext{
		Config: config.Config{},
		UserInfoClient: &fakeRegisterUserInfoModel{
			insertFn: func(ctx context.Context, data *model.UserInfo) error { return dupErr },
			findByEmail: func(ctx context.Context, email string) (*model.UserInfo, error) {
				return &model.UserInfo{ID: existingID, Email: email}, nil
			},
			deleteFn: func(ctx context.Context, id string) (int64, error) { return 0, nil },
		},
		UserAuthClient: &fakeRegisterUserAuthModel{
			findFn: func(ctx context.Context, id primitive.ObjectID) (*model.UserAuth, error) {
				return nil, model.ErrNotFound
			},
			insertFn: func(ctx context.Context, data *model.UserAuth) error {
				return dupErr
			},
		},
	}
	l := NewRegisterLogic(context.Background(), svcCtx)
	resp, err := l.RegisterV2(&pb.RegisterDataReq{Email: "race@example.com", Password: "p"})
	var codeErr *xerr.CodeError
	if !errors.As(err, &codeErr) || codeErr.GetErrCode() != xerr.EMAIL_REGISTERED_ERROR {
		t.Fatalf("concurrent resume insert must return EMAIL_REGISTERED_ERROR, got resp=%v err=%v", resp, err)
	}
	if resp != nil {
		t.Fatalf("failed resume must not return token data, got %v", resp)
	}
}

func TestRegisterV2ResumeUncertainInsertRecoversByLookup(t *testing.T) {
	dupErr := mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 11000}}}
	existingID := primitive.NewObjectID()
	findCalls := 0
	svcCtx := &svc.ServiceContext{
		Config: config.Config{},
		UserInfoClient: &fakeRegisterUserInfoModel{
			insertFn: func(ctx context.Context, data *model.UserInfo) error { return dupErr },
			findByEmail: func(ctx context.Context, email string) (*model.UserInfo, error) {
				return &model.UserInfo{ID: existingID, Email: email}, nil
			},
			deleteFn: func(ctx context.Context, id string) (int64, error) { return 0, nil },
		},
		UserAuthClient: &fakeRegisterUserAuthModel{
			findFn: func(ctx context.Context, id primitive.ObjectID) (*model.UserAuth, error) {
				findCalls++
				if findCalls == 1 {
					return nil, model.ErrNotFound
				}
				return &model.UserAuth{ID: primitive.NewObjectID(), UserInfoID: existingID}, nil
			},
			insertFn: func(ctx context.Context, data *model.UserAuth) error {
				return errors.New("connection reset")
			},
		},
	}
	l := NewRegisterLogic(context.Background(), svcCtx)
	resp, err := l.RegisterV2(&pb.RegisterDataReq{Email: "uncertain-resume@example.com", Password: "p"})
	if err != nil {
		t.Fatalf("uncertain resume insert confirmed by lookup should succeed, got %v", err)
	}
	if resp == nil || resp.ID != existingID.String()[10:34] {
		t.Fatalf("unexpected resumed response: %v", resp)
	}
}
