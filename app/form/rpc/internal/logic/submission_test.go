package logic

import (
	"context"
	"errors"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/form/rpc/pb"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type submissionModel struct {
	*fakeEntryFormModel
	form *model.EntryForm
}

func (m *submissionModel) InsertReturnID(_ context.Context, data *model.EntryForm, _ time.Time) (interface{}, error) {
	m.form = data
	return primitive.NewObjectID(), nil
}

func (m *submissionModel) UpdateSubmission(context.Context, *model.EntryForm) (*mongo.UpdateResult, error) {
	return &mongo.UpdateResult{}, nil
}

func TestSubmissionInitialRevisionAndMissingUpdate(t *testing.T) {
	uid := primitive.NewObjectID()
	ctx := ctxWithCaller(uid.Hex())
	s := svcWithSetting(func(context.Context, string) (*model.RecruitSetting, error) {
		return &model.RecruitSetting{Deadline: time.Now().Add(time.Hour)}, nil
	})
	m := &submissionModel{fakeEntryFormModel: &fakeEntryFormModel{findOneFn: func(context.Context, string) (*model.EntryForm, error) {
		return &model.EntryForm{UserId: uid}, nil
	}}}
	s.FormClient = m
	req := &pb.CreateReq{UserId: uid.Hex(), Avatar: "https://example.com/a.png"}
	resp, err := NewCreateFormLogic(ctx, s).CreateForm(req)
	if err != nil || m.form.SubmitRev != 1 || m.form.AdmissionStatus != "已报名" {
		t.Fatalf("inserted=%+v err=%v", m.form, err)
	}
	req.FormId = resp.FormID
	if _, err := NewUpdateFormLogic(ctx, s).UpdateForm(req); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("expected missing form, got %v", err)
	}
}
