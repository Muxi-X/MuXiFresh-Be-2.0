package logic

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/task/cmd/rpc/assignment/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/assignment/pb"
	"MuXiFresh-Be-2.0/app/task/model"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type assignments struct {
	model.AssignmentModel
	count int64
}

func (m assignments) Update(context.Context, *model.Assignment) (*mongo.UpdateResult, error) {
	return &mongo.UpdateResult{MatchedCount: m.count}, nil
}

func (m assignments) Delete(context.Context, string) (int64, error) { return m.count, nil }
func (m assignments) FindOne(context.Context, string) (*model.Assignment, error) {
	return &model.Assignment{Year: 2026, Semester: "spring"}, nil
}

func TestAssignmentWritesAndDetail(t *testing.T) {
	s := &svc.ServiceContext{}
	ctx := context.Background()
	id := primitive.NewObjectID().Hex()
	set := NewSetAssignmentLogic(ctx, s)
	for _, deadline := range []string{"invalid", "2026-02-30 00:00:00", "2026-01-01 00:00:00.5"} {
		if _, err := set.SetAssignment(&pb.SetAssignmentReq{Deadline: deadline}); err == nil {
			t.Fatal(deadline)
		}
	}
	for _, n := range []int64{0, 1} {
		s.AssignmentModelClient = assignments{count: n}
		var want error
		if n == 0 {
			want = model.ErrNotFound
		}
		for _, deadline := range []string{"", "2026-01-01 00:00:00"} {
			if _, err := set.SetAssignment(&pb.SetAssignmentReq{AssignmentID: id, Deadline: deadline}); err != want {
				t.Fatal(deadline, n, err)
			}
		}
		if _, err := NewDelAssignmentLogic(ctx, s).DelAssignment(&pb.DelAssignmentReq{AssignmentID: id}); err != want {
			t.Fatal(n, err)
		}
	}
	if r, err := NewGetAssignmentInfoLogic(ctx, s).GetAssignmentInfo(&pb.GetAssignmentInfoReq{}); err != nil || r.Year != 2026 || r.Semester != "spring" {
		t.Fatal(r, err)
	}
}
