package logic

import (
	"context"
	"errors"
	"time"

	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/app/schedule/model"
	pb2 "MuXiFresh-Be-2.0/app/user/cmd/rpc/user/pb"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type SetAdmissionStatusLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetAdmissionStatusLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetAdmissionStatusLogic {
	return &SetAdmissionStatusLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *SetAdmissionStatusLogic) SetAdmissionStatus(req *types.SetAdmissionStatusReq) (resp *types.SetAdmissionStatusResp, err error) {

	getUserTypeResp, err := l.svcCtx.UserClient.GetUserType(l.ctx, &pb2.GetUserTypeReq{
		UserId: ctxData.GetUserIdFromCtx(l.ctx),
	})
	if err != nil {
		return nil, err
	}
	if getUserTypeResp.UserType != globalKey.Admin && getUserTypeResp.UserType != globalKey.SuperAdmin {
		return nil, errors.New("permission denied")
	}

	schedule, err := l.svcCtx.ScheduleClient.FindOne(l.ctx, req.ScheduleID)
	if err != nil {
		return nil, err
	}
	user, err := l.svcCtx.UserInfoModel.FindOne(l.ctx, schedule.UserID.Hex())
	if err != nil {
		return nil, err
	}
	formID := user.EntryFormID
	if req.FormID != "" {
		formID, err = primitive.ObjectIDFromHex(req.FormID)
		if err != nil || formID.IsZero() {
			return nil, model.ErrInvalidObjectId
		}
	}
	// 单节点 MongoDB 不依赖事务。后续步骤失败时按相反顺序补偿已成功的写入。
	var undo []func(context.Context) error
	defer func() {
		if err == nil || len(undo) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(l.ctx), 5*time.Second)
		defer cancel()
		for i := len(undo) - 1; i >= 0; i-- {
			if e := undo[i](ctx); e != nil {
				l.Errorf("rollback admission status schedule=%s form=%s step=%d: %v", schedule.ID.Hex(), formID.Hex(), i, e)
			}
		}
	}()
	if !formID.IsZero() {
		form, findErr := l.svcCtx.EntryFormModel.FindOne(l.ctx, formID.Hex())
		if findErr != nil {
			err = findErr
			return nil, err
		}
		if form.UserId != schedule.UserID {
			err = model.ErrNotFound
			return nil, err
		}
		old := form.AdmissionStatus
		if err = checkAdmissionWrite(l.svcCtx.EntryFormModel.UpdateAdmissionStatus(l.ctx, formID, old, req.NewStatus)); err != nil {
			return nil, err
		}
		if formID != user.EntryFormID {
			return &types.SetAdmissionStatusResp{Flag: true}, nil
		}
		undo = append(undo, func(ctx context.Context) error {
			return checkAdmissionWrite(l.svcCtx.EntryFormModel.UpdateAdmissionStatus(ctx, formID, req.NewStatus, old))
		})
	}
	old := schedule.AdmissionStatus
	if err = checkAdmissionWrite(l.svcCtx.ScheduleClient.UpdateAdmissionStatus(l.ctx, schedule.ID, old, req.NewStatus)); err != nil {
		return nil, err
	}
	if req.NewStatus == globalKey.Formal && user.UserType != globalKey.SuperAdmin && user.UserType != globalKey.Admin {
		undo = append(undo, func(ctx context.Context) error {
			return checkAdmissionWrite(l.svcCtx.ScheduleClient.UpdateAdmissionStatus(ctx, schedule.ID, req.NewStatus, old))
		})
		if err = checkAdmissionWrite(l.svcCtx.UserInfoModel.UpdateUserTypeByID(l.ctx, schedule.UserID, globalKey.Normal)); err != nil {
			return nil, err
		}
	}
	return &types.SetAdmissionStatusResp{Flag: true}, nil
}

func checkAdmissionWrite(result *mongo.UpdateResult, err error) error {
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return model.ErrNotFound
	}
	return nil
}
