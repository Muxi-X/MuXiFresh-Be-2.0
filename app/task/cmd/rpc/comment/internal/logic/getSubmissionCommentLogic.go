package logic

import (
	"context"
	"errors"

	formmodel "MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/comment/internal/svc"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/comment/pb"
	"MuXiFresh-Be-2.0/app/task/model"
	"MuXiFresh-Be-2.0/common/convert"
	"MuXiFresh-Be-2.0/common/globalKey"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

type GetSubmissionCommentLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewGetSubmissionCommentLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetSubmissionCommentLogic {
	return &GetSubmissionCommentLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *GetSubmissionCommentLogic) GetSubmissionComment(in *pb.GetSubmissionCommentReq) (*pb.GetSubmissionCommentResp, error) {
	// 调用者身份由 API 层经 grpc metadata 注入（见 getsubmissioncommentlogic.go）
	callerID, err := callerIDFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	if _, err := checkSubmissionAccess(l.ctx, l.svcCtx, callerID, in.SubmissionID); err != nil {
		return nil, err
	}

	comments, err := l.svcCtx.CommentModel.FindBySubmissionID(l.ctx, in.SubmissionID)
	if err != nil {
		return nil, err
	}
	var cmtsWithUserInfo []*pb.Comment

	for _, comment := range comments {
		userInfo, err := l.svcCtx.UserInfoModel.FindOne(l.ctx, comment.UserId.Hex())
		if err != nil {
			return nil, err
		}
		entryForm, err := optionalEntryForm(l.ctx, l.svcCtx.EntryFormModel, userInfo.EntryFormID)
		if err != nil {
			return nil, err
		}
		var group string
		if entryForm.Grade != "" || entryForm.Group != "" {
			role := "成员"
			if userInfo.UserType == globalKey.Freshman {
				role = "新生"
			}
			group = entryForm.Grade + "级" + convert.GroupCvtChinese(entryForm.Group) + role
		}
		cmtsWithUserInfo = append(cmtsWithUserInfo, &pb.Comment{
			CommentID:  comment.ID.Hex(),
			Avatar:     userInfo.Avatar,
			NickName:   userInfo.NickName,
			Name:       userInfo.Name,
			FatherID:   comment.FatherId.Hex(),
			Group:      group,
			Content:    comment.Content,
			CreateTime: comment.CreateAt.In(model.CST).Format(model.DeadlineLayout),
		})
	}
	return &pb.GetSubmissionCommentResp{
		Comments: cmtsWithUserInfo,
	}, nil
}

// optionalEntryForm 仅用于展示附加资料，缺表时保留成员，其他错误仍返回。
func optionalEntryForm(ctx context.Context, forms formmodel.EntryFormModel, id primitive.ObjectID) (*formmodel.EntryForm, error) {
	if id.IsZero() {
		return &formmodel.EntryForm{}, nil
	}
	form, err := forms.FindOne(ctx, id.Hex())
	if errors.Is(err, formmodel.ErrNotFound) {
		return &formmodel.EntryForm{}, nil
	}
	return form, err
}
