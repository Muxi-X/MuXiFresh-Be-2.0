package logic

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	formmodel "MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/submission/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/submission/pb"
	"MuXiFresh-Be-2.0/app/task/model"
	"MuXiFresh-Be-2.0/common/globalKey"
	"MuXiFresh-Be-2.0/common/tool"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type SetSubmissionLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewSetSubmissionLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetSubmissionLogic {
	return &SetSubmissionLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *SetSubmissionLogic) SetSubmission(in *pb.SetSubmissionReq) (*pb.SetSubmissionResp, error) {

	userId, err := primitive.ObjectIDFromHex(in.UserId)
	if err != nil {
		return nil, err
	}

	assignmentID, err := primitive.ObjectIDFromHex(in.AssignmentID)
	if err != nil {
		return nil, err
	}

	assignment, err := l.svcCtx.AssignmentModel.FindOne(l.ctx, in.AssignmentID)
	if err != nil {
		return nil, err
	}
	// 组别/身份校验（N-L3）：白名单制——
	// freshman 仅可提交本组作业；normal（管理员录取设置的老成员，可能无报名表）
	// /admin/super_admin 豁免；其余未知类型一律拒绝（fail closed）
	userInfo, err := l.svcCtx.UserInfoModel.FindOne(l.ctx, in.UserId)
	if err != nil {
		return nil, err
	}
	switch userInfo.UserType {
	case globalKey.Normal, globalKey.Admin, globalKey.SuperAdmin:
		// 豁免
	case globalKey.Freshman:
		entryForm, err := l.svcCtx.EntryFormModel.FindOneByUserId(l.ctx, in.UserId)
		if err != nil {
			if errors.Is(err, formmodel.ErrNotFound) {
				return nil, errors.New("尚未报名，无权提交作业")
			}
			return nil, err
		}
		if !strings.EqualFold(entryForm.Group, assignment.Group) {
			return nil, errors.New("无权提交该组的作业")
		}
	default:
		return nil, errors.New("无权提交作业")
	}

	dl, err := model.ParseDeadline(assignment.Deadline)
	if err != nil {
		return nil, err
	}
	if !dl.IsZero() && time.Now().After(dl) {
		return &pb.SetSubmissionResp{
			Flag: false,
		}, nil
	}

	// 拒绝前端上传失败拼出的坏值（如 "undefined"），并清洗空项
	urls, err := tool.ValidateResourceURLs(in.Urls)
	if err != nil {
		return nil, err
	}

	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		latest, readErr := l.svcCtx.SubmissionModel.Latest(l.ctx, userId, assignmentID)
		version := int64(1)
		if readErr == nil {
			version = latest.Version + 1
		} else if !errors.Is(readErr, model.ErrNotFound) {
			return nil, readErr
		}
		err = l.svcCtx.SubmissionModel.Insert(l.ctx, &model.Submission{
			UserId:       userId,
			AssignmentID: assignmentID,
			Urls:         urls,
			Status:       globalKey.WaitComment,
			Version:      version,
		})
		if err == nil {
			return &pb.SetSubmissionResp{Flag: true}, nil
		}
		if !mongo.IsDuplicateKeyError(err) {
			return nil, err
		}
		// 并发提交抢占版本，重新读取最高版本再试。
	}
	return nil, fmt.Errorf("提交冲突，请重试: %w", err)
}
