package assigned

import (
	"context"
	"strconv"

	"MuXiFresh-Be-2.0/app/task/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/assignment/assignmentclient"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetAssignmentInfoLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetAssignmentInfoLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetAssignmentInfoLogic {
	return &GetAssignmentInfoLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *GetAssignmentInfoLogic) GetAssignmentInfo(req *types.GetAssignmentInfoReq) (resp *types.GetAssignmentInfoResp, err error) {
	getInfoResp, err := l.svcCtx.AssignmentClient.GetAssignmentInfo(l.ctx, &assignmentclient.GetAssignmentInfoReq{AssignmentID: req.AssignmentID})
	if err != nil {
		return nil, err
	}
	return &types.GetAssignmentInfoResp{
		TitleText: getInfoResp.TitleText,
		Content:   getInfoResp.Content,
		Urls:      getInfoResp.Urls,
		Deadline:  getInfoResp.Deadline,
		Year:      strconv.FormatInt(getInfoResp.Year, 10),
		Semester:  getInfoResp.Semester,
	}, nil
}
