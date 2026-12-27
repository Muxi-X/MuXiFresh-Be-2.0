package assigned

import (
	"context"
	"testing"

	"MuXiFresh-Be-2.0/app/task/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/api/internal/types"
	a "MuXiFresh-Be-2.0/app/task/cmd/rpc/assignment/assignmentclient"
	u "MuXiFresh-Be-2.0/app/user/cmd/rpc/user/userclient"
	"MuXiFresh-Be-2.0/common/globalKey"

	"google.golang.org/grpc"
)

type adminClient struct{ u.UserClient }

func (adminClient) GetUserType(context.Context, *u.GetUserTypeReq, ...grpc.CallOption) (*u.GetUserTypeResp, error) {
	return &u.GetUserTypeResp{UserType: globalKey.Admin}, nil
}

type assignmentClient struct{ a.AssignmentClient }

func (assignmentClient) DelAssignment(context.Context, *a.DelAssignmentReq, ...grpc.CallOption) (*a.DelAssignmentResp, error) {
	return nil, context.DeadlineExceeded
}

func (assignmentClient) GetAssignmentInfo(context.Context, *a.GetAssignmentInfoReq, ...grpc.CallOption) (*a.GetAssignmentInfoResp, error) {
	return &a.GetAssignmentInfoResp{Year: 2026, Semester: "spring"}, nil
}

func TestAssignmentRPCMapping(t *testing.T) {
	ctx := context.Background()
	s := &svc.ServiceContext{UserClient: adminClient{}, AssignmentClient: assignmentClient{}}
	if r, err := NewDelAssignmentLogic(ctx, s).DelAssignment(&types.DelAssignmentReq{}); r != nil || err != context.DeadlineExceeded {
		t.Fatal(r, err)
	}
	if r, err := NewGetAssignmentInfoLogic(ctx, s).GetAssignmentInfo(&types.GetAssignmentInfoReq{}); err != nil || r.Year != "2026" || r.Semester != "spring" {
		t.Fatal(r, err)
	}
}
