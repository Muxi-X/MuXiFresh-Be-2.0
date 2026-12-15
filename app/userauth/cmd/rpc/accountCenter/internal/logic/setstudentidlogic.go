package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"
	"context"
	"errors"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/logx"
)

// ccnuLogin 可在测试中替换，避免用例走真实 CAS 网络。
var ccnuLogin = tool.CCNULogin

type SetStudentIDLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewSetStudentIDLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetStudentIDLogic {
	return &SetStudentIDLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *SetStudentIDLogic) SetStudentID(in *pb.SetStudentIDReq) (*pb.SetStudentIDResp, error) {

	// 学号已绑定则拒绝；查询失败（非"不存在"）必须 fail closed，
	// 否则数据库抖动时会把已绑定学号当成未绑定并覆盖他人账号。
	_, err := l.svcCtx.UserInfoClient.FindByStudentID(l.ctx, in.StudentID)
	if err == nil {
		return nil, errors.New("the student_id  already bind")
	}
	if !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}
	//一站式登录
	if !ccnuLogin(in.StudentID, in.Password) {
		return nil, errors.New("student_id or password is wrong")
	}
	//存userinfo
	uid, err := primitive.ObjectIDFromHex(in.UserId)
	if err != nil {
		return nil, err
	}
	_, err = l.svcCtx.UserInfoClient.Update(l.ctx, &model.UserInfo{
		ID:        uid,
		StudentID: in.StudentID,
		UpdateAt:  time.Now(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.SetStudentIDResp{
		Flag: true,
	}, nil
}
