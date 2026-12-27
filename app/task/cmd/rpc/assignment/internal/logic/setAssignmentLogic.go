package logic

import (
	"context"

	"MuXiFresh-Be-2.0/app/task/cmd/rpc/assignment/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/assignment/pb"
	"MuXiFresh-Be-2.0/app/task/model"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"

	"github.com/jinzhu/copier"
	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

type SetAssignmentLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewSetAssignmentLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetAssignmentLogic {
	return &SetAssignmentLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *SetAssignmentLogic) SetAssignment(in *pb.SetAssignmentReq) (*pb.SetAssignmentResp, error) {

	assignment := model.Assignment{}
	if err := copier.Copy(&assignment, in); err != nil {
		return nil, err
	}
	if _, err := model.ParseDeadline(assignment.Deadline); err != nil {
		return nil, err
	}

	urls, err := tool.ValidateResourceURLs(assignment.Urls)
	if err != nil {
		return nil, err
	}
	assignment.Urls = urls

	if in.AssignmentID == globalKey.NULL {
		//布置
		if err := l.svcCtx.AssignmentModelClient.Insert(l.ctx, &assignment); err != nil {
			return nil, err
		}
	} else {
		//更新
		assignment.ID, err = primitive.ObjectIDFromHex(in.AssignmentID)
		if err != nil {
			return nil, model.ErrInvalidObjectId
		}

		result, err := l.svcCtx.AssignmentModelClient.Update(l.ctx, &assignment)
		if err != nil {
			return nil, err
		}
		if result.MatchedCount == 0 {
			return nil, model.ErrNotFound
		}
	}

	return &pb.SetAssignmentResp{
		Flag: true,
	}, nil
}
