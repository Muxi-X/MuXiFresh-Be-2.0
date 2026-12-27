package logic

import (
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/tool"
	"MuXiFresh-Be-2.0/common/xerr"
	"context"
	"errors"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/logx"
)

type CcnuLoginLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewCcnuLoginLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CcnuLoginLogic {
	return &CcnuLoginLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

func (l *CcnuLoginLogic) CcnuLogin(in *pb.CcnuLoginReq) (*pb.CcnuLoginResp, error) {

	//查看是否绑定：仅明确未绑定时返回业务提示，数据库异常不能误报为未绑定。
	userInfo, err := l.svcCtx.UserInfoClient.FindByStudentID(l.ctx, in.StudentID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, errors.New("not bind to email")
		}
		l.Errorf("ccnu login lookup student %s failed: %v", in.StudentID, err)
		return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "服务繁忙，请稍后重试")
	}
	// 一站式登录：网络/上游异常单独返回，便于调用方与密码错误区分。
	matched, err := tool.CCNULogin(l.ctx, in.StudentID, in.Password)
	if err != nil {
		l.Errorf("ccnu login for %s failed: %v", in.StudentID, err)
		return nil, xerr.NewErrCodeMsg(xerr.SERVER_COMMON_ERROR, "认证服务繁忙，请稍后重试")
	}
	if !matched {
		return nil, errors.New("student_id or password is wrong")
	}
	//返回userinfoID
	return &pb.CcnuLoginResp{
		UserinfoID: userInfo.ID.String()[10:34],
	}, nil
}
