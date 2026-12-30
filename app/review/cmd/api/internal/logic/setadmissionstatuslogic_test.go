package logic

import (
	"context"
	"errors"
	"testing"
	"time"

	form "MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/app/schedule/model"
	user "MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/globalKey"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

func TestAdmissionRowsByCycle(t *testing.T) {
	s := schoolReviewSvc()
	f := s.EntryFormModel.(*reviewForms)
	first := f.forms[0]
	first.AdmissionStatus = globalKey.Formal
	current := &form.EntryForm{ID: primitive.NewObjectID(), UserId: first.UserId}
	legacyHistory := &form.EntryForm{ID: primitive.NewObjectID(), UserId: first.UserId}
	f.forms = []*form.EntryForm{first, {ID: primitive.NewObjectID(), UserId: first.UserId, AdmissionStatus: globalKey.Registered}, current, legacyHistory}
	users, err := s.UserInfoModel.FindByUserIds(context.Background(), []string{first.UserId.Hex()})
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range users {
		if user.ID == first.UserId {
			user.EntryFormID = current.ID
		}
	}
	s.ScheduleClient.(*reviewSchedules).schedules[0].AdmissionStatus = globalKey.Internship
	rows := func(filter string) []types.Row {
		out, err := buildReviewRows(context.Background(), s, "", "", "", filter, time.Time{}, time.Time{}, []string{"2026autumn"})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := rows("")
	if len(all) != 4 || all[0].AdmissionStatus != globalKey.Formal || all[1].AdmissionStatus != globalKey.Registered || all[2].AdmissionStatus != globalKey.Internship || all[3].AdmissionStatus != "" {
		t.Fatal(all)
	}
	if got := rows(globalKey.Formal); len(got) != 1 || got[0].FormID != first.ID.Hex() {
		t.Fatal(got)
	}
	if got := rows(globalKey.Internship); len(got) != 1 || got[0].FormID != current.ID.Hex() {
		t.Fatal(got)
	}
}

type admissionForms struct {
	form.EntryFormModel
	f    form.EntryForm
	miss bool
}

func (m *admissionForms) FindOne(context.Context, string) (*form.EntryForm, error) { return &m.f, nil }
func (m *admissionForms) UpdateAdmissionStatus(ctx context.Context, id primitive.ObjectID, old, next string) (*mongo.UpdateResult, error) {
	if ctx.Err() != nil || m.miss || m.f.ID != id || m.f.AdmissionStatus != old {
		return &mongo.UpdateResult{}, nil
	}
	m.f.AdmissionStatus = next
	return &mongo.UpdateResult{MatchedCount: 1}, nil
}

type admissionSchedules struct {
	model.ScheduleModel
	s    model.Schedule
	miss bool
}

func (m *admissionSchedules) FindOne(context.Context, string) (*model.Schedule, error) {
	return &m.s, nil
}

func (m *admissionSchedules) UpdateAdmissionStatus(ctx context.Context, id primitive.ObjectID, old, next string) (*mongo.UpdateResult, error) {
	if ctx.Err() != nil || m.miss || m.s.ID != id || m.s.AdmissionStatus != old {
		return &mongo.UpdateResult{}, nil
	}
	m.s.AdmissionStatus = next
	return &mongo.UpdateResult{MatchedCount: 1}, nil
}

type admissionUsers struct {
	user.UserInfoModel
	u        user.UserInfo
	cancel   context.CancelFunc
	miss     bool
	promoted bool
}

func (m *admissionUsers) FindOne(context.Context, string) (*user.UserInfo, error) { return &m.u, nil }
func (m *admissionUsers) UpdateUserTypeByID(_ context.Context, _ primitive.ObjectID, role string) (*mongo.UpdateResult, error) {
	if m.cancel != nil {
		m.cancel()
		return nil, context.Canceled
	}
	if m.miss {
		return &mongo.UpdateResult{}, nil
	}
	m.promoted = role == globalKey.Normal
	return &mongo.UpdateResult{MatchedCount: 1}, nil
}

func TestSetAdmissionStatus(t *testing.T) {
	for _, tc := range []string{"history", "current", "legacy", "foreign", "form miss", "schedule miss", "promotion miss", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			uid, fid := primitive.NewObjectID(), primitive.NewObjectID()
			ctx, cancel := context.WithCancel(commentCtx(primitive.NewObjectID().Hex()))
			defer cancel()
			f := &admissionForms{f: form.EntryForm{ID: fid, UserId: uid}, miss: tc == "form miss"}
			s := &admissionSchedules{s: model.Schedule{ID: primitive.NewObjectID(), UserID: uid, AdmissionStatus: globalKey.Internship}, miss: tc == "schedule miss"}
			u := &admissionUsers{u: user.UserInfo{ID: uid, EntryFormID: fid}, miss: tc == "promotion miss"}
			req := &types.SetAdmissionStatusReq{ScheduleID: s.s.ID.Hex(), FormID: fid.Hex(), NewStatus: globalKey.Formal}
			var wantErr error
			wantForm, wantSchedule := "", globalKey.Internship
			switch tc {
			case "history":
				u.u.EntryFormID = primitive.NewObjectID()
				wantForm = globalKey.Formal
			case "current", "legacy":
				if tc == "legacy" {
					req.FormID = ""
				}
				wantForm, wantSchedule = globalKey.Formal, globalKey.Formal
			case "cancel":
				u.cancel = cancel
				wantErr = context.Canceled
			default:
				if tc == "foreign" {
					f.f.UserId = primitive.NewObjectID()
				}
				wantErr = model.ErrNotFound
			}
			resp, err := NewSetAdmissionStatusLogic(ctx, &svc.ServiceContext{UserClient: &fakeUserClient{userType: globalKey.Admin}, EntryFormModel: f, ScheduleClient: s, UserInfoModel: u}).SetAdmissionStatus(req)
			if !errors.Is(err, wantErr) || (err == nil && !resp.Flag) || f.f.AdmissionStatus != wantForm || s.s.AdmissionStatus != wantSchedule || u.promoted != (wantSchedule == globalKey.Formal) {
				t.Fatalf("form=%q schedule=%q promoted=%v err=%v", f.f.AdmissionStatus, s.s.AdmissionStatus, u.promoted, err)
			}
		})
	}
}
