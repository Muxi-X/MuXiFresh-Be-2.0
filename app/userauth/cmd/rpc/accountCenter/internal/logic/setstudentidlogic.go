package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"errors"
	"go.mongodb.org/mongo-driver/bson/primitive"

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
	// 一站式登录：网络/上游异常单独返回，便于调用方与密码错误区分。
	matched, err := ccnuLogin(l.ctx, in.StudentID, in.Password)
	if err != nil {
		l.Errorf("ccnu login for %s failed: %v", in.StudentID, err)
		return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "认证服务繁忙，请稍后重试")
	}
	if !matched {
		return nil, errors.New("student_id or password is wrong")
	}
	//存userinfo
	uid, err := primitive.ObjectIDFromHex(in.UserId)
	if err != nil {
		return nil, err
	}
	// 定向更新 student_id，避免整文档 $set 把 TestResult 等历史字段零值写回；
	// student_id 唯一索引兜底并发查重与更新之间的竞态。
	res, err := l.svcCtx.UserInfoClient.UpdateStudentIDByID(l.ctx, uid, in.StudentID)
	if err != nil {
		if model.IsDuplicateKey(err) {
			return nil, errors.New("the student_id  already bind")
		}
		return nil, err
	}
	if res == nil || res.MatchedCount == 0 {
		return nil, errors.New("user not found")
	}
	return &pb.SetStudentIDResp{
		Flag: true,
	}, nil
}
