package logic

import (
	"context"
	"errors"
	"testing"

	"MuXiFresh-Be-2.0/app/form/api/internal/svc"
	"MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/form/rpc/entryformclient"
	scheduleModel "MuXiFresh-Be-2.0/app/schedule/model"
	userModel "MuXiFresh-Be-2.0/app/userauth/model"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/grpc"
)

// 用两个回调固定 A 删除与 B 更新的先后顺序，不依赖 sleep 或 goroutine 调度。
type revisionForm struct {
	*fakeEntryFormModel
	entryformclient.EntryFormClient
	rev                        int64
	beforeDelete, beforeUpdate func()
}

func (f *revisionForm) DeleteIfSubmitRev(_ context.Context, _ primitive.ObjectID, rev int64) (int64, error) {
	if f.beforeDelete != nil {
		f.beforeDelete()
	}
	if f.rev != rev {
		return 0, nil
	}
	f.rev = 0
	return 1, nil
}

func (f *revisionForm) UpdateForm(context.Context, *entryformclient.CreateReq, ...grpc.CallOption) (*entryformclient.CreateResp, error) {
	if f.beforeUpdate != nil {
		f.beforeUpdate()
	}
	if f.rev == 0 {
		return nil, model.ErrNotFound
	}
	f.rev++
	return &entryformclient.CreateResp{}, nil
}

func TestRollbackUnassociatedForm_ConcurrentReuse(t *testing.T) {
	for _, deleteFirst := range []bool{false, true} {
		uid, fid, sid := primitive.NewObjectID(), primitive.NewObjectID(), primitive.NewObjectID()
		ctx := context.Background()
		f := &revisionForm{rev: 1, fakeEntryFormModel: &fakeEntryFormModel{
			findByCycleFn: func(context.Context, string, string) (*model.EntryForm, error) {
				return &model.EntryForm{ID: fid, UserId: uid}, nil
			},
		}}
		var linked primitive.ObjectID
		s := &svc.ServiceContext{
			EntryFormModel: f, FormClient: f,
			ScheduleModel: &fakeScheduleModel{findByUser: func(context.Context, string) (*scheduleModel.Schedule, error) {
				return &scheduleModel.Schedule{ID: sid, UserID: uid}, nil
			}},
			UserInfoModelClient: &fakeUserInfoUpdateModel{
				findFn: func(context.Context, string) (*userModel.UserInfo, error) {
					return &userModel.UserInfo{ID: uid, EntryFormID: linked}, nil
				},
				updateFn: func(_ context.Context, data *userModel.UserInfo) (*mongo.UpdateResult, error) {
					linked = data.EntryFormID
					return &mongo.UpdateResult{MatchedCount: 1}, nil
				},
			},
		}
		rollbackA := func() { rollbackUnassociatedForm(ctx, s, uid.Hex(), fid) }
		submitB := func() error { return submitEntryForm(ctx, s, uid.Hex(), newCreateReq()) }
		if deleteFirst {
			// B 已读到 F，但 A 先删掉了它，B 必须停在 UpdateForm。
			f.beforeUpdate = rollbackA
			if err := submitB(); !errors.Is(err, model.ErrNotFound) || !linked.IsZero() || f.rev != 0 {
				t.Fatalf("linked deleted form: err=%v, linked=%s, rev=%d", err, linked, f.rev)
			}
		} else {
			// A 读完未关联的 userinfo，B 在 A 真正删除前更新并关联了 F。
			f.beforeDelete = func() {
				if err := submitB(); err != nil {
					t.Fatal(err)
				}
			}
			rollbackA()
			if linked != fid || f.rev != 2 {
				t.Fatalf("lost reused form: linked=%s, rev=%d", linked, f.rev)
			}
		}
	}
}

type rollbackSchedule struct {
	*fakeScheduleModel
	deleteFn func(context.Context, primitive.ObjectID, primitive.ObjectID) (int64, error)
}

func (s *rollbackSchedule) DeleteInitialSubmission(ctx context.Context, id, uid primitive.ObjectID) (int64, error) {
	return s.deleteFn(ctx, id, uid)
}

func TestScheduleRollbackAfterFailedAssociation(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		existing, linked, missing bool
		readErr                   error
		wantDelete                bool
	}{
		{name: "新建后请求取消", wantDelete: true},
		{name: "用户不存在", missing: true, readErr: userModel.ErrNotFound, wantDelete: true},
		{name: "已有进度", existing: true},
		{name: "已关联", linked: true},
		{name: "无法确认", readErr: errors.New("offline")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uid, sid := primitive.NewObjectID(), primitive.NewObjectID()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			deleted := false
			sm := &rollbackSchedule{fakeScheduleModel: &fakeScheduleModel{
				upsertFn: func(context.Context, *scheduleModel.Schedule) (*mongo.UpdateResult, error) {
					if tc.existing {
						return &mongo.UpdateResult{MatchedCount: 1}, nil
					}
					return &mongo.UpdateResult{UpsertedID: sid}, nil
				},
				findByUser: func(context.Context, string) (*scheduleModel.Schedule, error) {
					return &scheduleModel.Schedule{ID: sid}, nil
				},
			}, deleteFn: func(ctx context.Context, id, user primitive.ObjectID) (int64, error) {
				if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || id != sid || user != uid {
					t.Fatalf("rollback: %s %s %v", id, user, ctx)
				}
				deleted = true
				return 1, nil
			}}
			ui := &fakeUserInfoUpdateModel{
				updateFn: func(_ context.Context, data *userModel.UserInfo) (*mongo.UpdateResult, error) {
					if data.ScheduleID != sid {
						t.Fatal("wrong schedule")
					}
					cancel()
					if tc.missing {
						return &mongo.UpdateResult{}, nil
					}
					return nil, context.Canceled
				},
				findFn: func(ctx context.Context, id string) (*userModel.UserInfo, error) {
					if ctx.Err() != nil || id != uid.Hex() {
						t.Fatal("invalid rollback lookup")
					}
					if tc.readErr != nil {
						return nil, tc.readErr
					}
					info := &userModel.UserInfo{ID: uid}
					if tc.linked {
						info.ScheduleID = sid
					}
					return info, nil
				},
			}
			err := upsertScheduleAndAssociate(ctx, &svc.ServiceContext{ScheduleModel: sm, UserInfoModelClient: ui}, uid.Hex(), primitive.NewObjectID())
			if err == nil || deleted != tc.wantDelete {
				t.Fatalf("err=%v deleted=%v", err, deleted)
			}
		})
	}
}
