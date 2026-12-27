package logic

import (
	"context"
	"errors"
	"strings"
	"time"

	"MuXiFresh-Be-2.0/app/schedule/model"
	"MuXiFresh-Be-2.0/app/schedule/rpc/internal/svc"
	"MuXiFresh-Be-2.0/app/schedule/rpc/pb"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type CreateLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewCreateLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateLogic {
	return &CreateLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *CreateLogic) Create(in *pb.CreateReq) (*pb.CreateResp, error) {
	// 归属校验：只允许为调用者本人创建进度，RPC 直连不可信（fail closed）
	callerID, err := callerIDFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	if callerID != in.UserId {
		return nil, errors.New("无权创建该进度")
	}
	uid, err := primitive.ObjectIDFromHex(in.UserId)
	if err != nil {
		return nil, err
	}
	scheduleID, err := l.svcCtx.ScheduleClient.InsertGetID(l.ctx, &model.Schedule{
		UserID:          uid,
		EntryFormStatus: "未提交",
		AdmissionStatus: "未报名",
		UpdateAt:        time.Now(),
		CreateAt:        time.Now(),
	})
	var sid primitive.ObjectID
	switch {
	case mongo.IsDuplicateKeyError(err):
		// user_id 唯一索引冲突时复用已有进度，重试上次可能失败的关联。
		existing, lookupErr := l.svcCtx.ScheduleClient.FindOneByUserId(l.ctx, in.UserId)
		if lookupErr != nil {
			return nil, lookupErr
		}
		sid = existing.ID
	case err != nil:
		return nil, err
	default:
		sid, err = primitive.ObjectIDFromHex(strings.TrimSuffix(strings.TrimPrefix(scheduleID, `ObjectID("`), `")`))
		if err != nil {
			return nil, err
		}
	}
	result, err := l.svcCtx.UserInfoClient.UpdateScheduleByID(l.ctx, uid, sid)
	if err != nil {
		return nil, err
	}
	if result.MatchedCount == 0 {
		return nil, model.ErrNotFound
	}
	return &pb.CreateResp{
		Flag: true,
	}, nil
}
