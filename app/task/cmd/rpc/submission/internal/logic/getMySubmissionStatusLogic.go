package logic

import (
	"context"
	"errors"

	"MuXiFresh-Be-2.0/app/task/cmd/rpc/submission/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/submission/pb"
	"MuXiFresh-Be-2.0/app/task/model"
	"MuXiFresh-Be-2.0/common/globalKey"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

type GetMySubmissionStatusLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewGetMySubmissionStatusLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetMySubmissionStatusLogic {
	return &GetMySubmissionStatusLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *GetMySubmissionStatusLogic) GetMySubmissionStatus(in *pb.GetMySubmissionStatusReq) (*pb.GetMySubmissionStatusResp, error) {

	uid, err := primitive.ObjectIDFromHex(in.UserId)
	if err != nil {
		return nil, err
	}
	aid, err := primitive.ObjectIDFromHex(in.AssignmentID)
	if err != nil {
		return nil, err
	}
	latest, err := l.svcCtx.SubmissionModel.Latest(l.ctx, uid, aid)
	switch {
	case errors.Is(err, model.ErrNotFound):
		return &pb.GetMySubmissionStatusResp{Status: globalKey.NotSubmitted}, nil
	case err != nil:
		return nil, err
	case latest.Status == globalKey.Reviewed:
		return &pb.GetMySubmissionStatusResp{Status: globalKey.Reviewed}, nil
	default:
		return &pb.GetMySubmissionStatusResp{Status: globalKey.Submitted}, nil
	}
}
