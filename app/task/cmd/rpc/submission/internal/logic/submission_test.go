package logic

import (
	"context"
	"reflect"
	"testing"

	"MuXiFresh-Be-2.0/app/task/cmd/rpc/submission/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/submission/pb"
	"MuXiFresh-Be-2.0/app/task/model"
	user "MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/globalKey"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type submissions struct {
	model.SubmissionModel
	latest    *model.Submission
	versions  []int64
	conflicts int
	insertErr error
}

func (m *submissions) Latest(context.Context, primitive.ObjectID, primitive.ObjectID) (*model.Submission, error) {
	if m.latest == nil {
		return nil, model.ErrNotFound
	}
	return m.latest, nil
}

func (m *submissions) Insert(_ context.Context, s *model.Submission) error {
	m.versions = append(m.versions, s.Version)
	if m.insertErr != nil {
		return m.insertErr
	}
	m.latest = s
	if len(m.versions) <= m.conflicts {
		return mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 11000}}}
	}
	return nil
}

func (m *submissions) FindByAssignmentID(context.Context, string) ([]*model.SubmissionStats, error) {
	return []*model.SubmissionStats{{UserId: m.latest.UserId, Status: m.latest.Status}}, nil
}

type users struct{ user.UserInfoModel }

func (users) FindOne(context.Context, string) (*user.UserInfo, error) {
	return &user.UserInfo{Name: "老成员", UserType: globalKey.Normal}, nil
}

type assignments struct {
	model.AssignmentModel
	deadline string
}

func (m assignments) FindOne(context.Context, string) (*model.Assignment, error) {
	return &model.Assignment{Deadline: m.deadline}, nil
}

func TestSubmissionRetryAndStatus(t *testing.T) {
	ctx := context.Background()
	m := &submissions{conflicts: 1}
	s := &svc.ServiceContext{SubmissionModel: m, UserInfoModel: users{}, AssignmentModel: assignments{}}
	uid, aid := primitive.NewObjectID().Hex(), primitive.NewObjectID().Hex()
	status := func(want string) {
		t.Helper()
		r, err := NewGetMySubmissionStatusLogic(ctx, s).GetMySubmissionStatus(&pb.GetMySubmissionStatusReq{UserId: uid, AssignmentID: aid})
		if err != nil || r.Status != want {
			t.Fatal(r, err)
		}
	}
	status(globalKey.NotSubmitted)
	m.latest = &model.Submission{Version: 7, Status: globalKey.Reviewed}
	status(globalKey.Reviewed)
	l := NewSetSubmissionLogic(ctx, s)
	req := &pb.SetSubmissionReq{UserId: uid, AssignmentID: aid}
	if r, err := l.SetSubmission(req); err != nil || !r.Flag || !reflect.DeepEqual(m.versions, []int64{8, 9}) {
		t.Fatal(r, err, m.versions)
	}
	status(globalKey.Submitted)
	all, err := NewGetAllSubmissionStatusLogic(ctx, s).GetAllSubmissionStatus(&pb.GetAllSubmissionStatusReq{AssignmentID: aid})
	if err != nil || len(all.Completions) != 1 || all.Completions[0].UserId != uid || all.Completions[0].Grade != "" || all.Completions[0].Name != "老成员" || all.Completions[0].Status != globalKey.WaitComment {
		t.Fatal(all, err)
	}
	m.latest = nil
	m.versions = nil
	m.conflicts = 10
	if _, err := l.SetSubmission(req); err == nil || err.Error() != "提交冲突，请重试" || !reflect.DeepEqual(m.versions, []int64{1, 2, 3, 4, 5}) {
		t.Fatal(err, m.versions)
	}
	m.versions = nil
	m.insertErr = context.DeadlineExceeded
	if _, err := l.SetSubmission(req); err != m.insertErr || len(m.versions) != 1 {
		t.Fatal(err, m.versions)
	}
	s.AssignmentModel = assignments{deadline: "2000-01-01 00:00:00"}
	if r, err := l.SetSubmission(req); err != nil || r.Flag {
		t.Fatal(r, err)
	}
	s.AssignmentModel = assignments{deadline: "invalid"}
	if _, err := l.SetSubmission(req); err == nil {
		t.Fatal("invalid deadline")
	}
}
