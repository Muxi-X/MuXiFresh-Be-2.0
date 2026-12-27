package logic

import (
	"context"
	"errors"
	"time"

	"MuXiFresh-Be-2.0/app/form/api/internal/svc"
	"MuXiFresh-Be-2.0/app/form/api/internal/types"
	"MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/form/rpc/entryformclient"
	scheduleModel "MuXiFresh-Be-2.0/app/schedule/model"
	externalModel "MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"

	"github.com/zeromicro/go-zero/core/logx"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/grpc/metadata"
)

// submitEntryForm 是报名与重报的公共落库流程：幂等地确保用户拥有本届报名表，
// 再建立 schedule 与 userinfo 关联。POST /form 与 PUT /form（往届表重报）共用。
func submitEntryForm(ctx context.Context, svcCtx *svc.ServiceContext, userId string, req *types.CreateReq) error {
	formID, created, err := ensureCurrentCycleForm(ctx, svcCtx, userId, req)
	if err != nil {
		return err
	}
	if err := upsertScheduleAndAssociate(ctx, svcCtx, userId, formID); err != nil {
		// 仅回滚本次新建的表；复用的既有表是用户已提交内容，不能删
		if created {
			rollbackUnassociatedForm(ctx, svcCtx, userId, formID)
		}
		return err
	}
	return nil
}

// ensureCurrentCycleForm 确保用户拥有一份本届报名表并返回其 ID。
//
// 先查本届是否已有表：已存在则用本次提交内容覆盖（重复提交/并发双击/重报后再次
// 提交都幂等），不存在才新建。先查后建而非"建失败再回查"，避免把非重复键的失败
// （mongo 抖动、avatar 校验失败）误判为并发。
// 并发下两个请求都判定"不存在"时，后到者会撞唯一索引，此时回查复用先到者建的表。
func ensureCurrentCycleForm(ctx context.Context, svcCtx *svc.ServiceContext, userId string, req *types.CreateReq) (primitive.ObjectID, bool, error) {
	existing, err := findCurrentCycleForm(ctx, svcCtx, userId)
	switch {
	case err == nil:
		rpcReq := toRPCReq(userId, req)
		rpcReq.FormId = existing.ID.Hex()
		if _, err := svcCtx.FormClient.UpdateForm(withCaller(ctx, userId), rpcReq); err != nil {
			return primitive.NilObjectID, false, err
		}
		return existing.ID, false, nil
	case !errors.Is(err, model.ErrNotFound):
		return primitive.NilObjectID, false, err
	}

	created, err := svcCtx.FormClient.CreateForm(withCaller(ctx, userId), toRPCReq(userId, req))
	if err == nil {
		id, err := primitive.ObjectIDFromHex(created.FormID)
		if err != nil {
			return primitive.NilObjectID, false, err
		}
		return id, true, nil
	}
	// 并发：另一请求可能已建好本届表。复用前用本次内容覆盖，避免本次提交被静默丢弃。
	if existing, lookErr := findCurrentCycleForm(ctx, svcCtx, userId); lookErr == nil {
		rpcReq := toRPCReq(userId, req)
		rpcReq.FormId = existing.ID.Hex()
		if _, err := svcCtx.FormClient.UpdateForm(withCaller(ctx, userId), rpcReq); err != nil {
			return primitive.NilObjectID, false, err
		}
		return existing.ID, false, nil
	}
	return primitive.NilObjectID, false, err
}

// findCurrentCycleForm 返回用户本届的报名表。
//
// 除按显式 cycle 精确匹配外，也把"无 cycle 但 createAt 落在本届"的存量表（本次
// 改动上线前创建）视为本届，否则会对老数据重复建表，导致同届出现两份表。
func findCurrentCycleForm(ctx context.Context, svcCtx *svc.ServiceContext, userId string) (*model.EntryForm, error) {
	cycle := model.CycleOf(time.Now())

	form, err := svcCtx.EntryFormModel.FindByUserIdAndCycle(ctx, userId, cycle)
	if err == nil {
		return form, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}

	latest, err := svcCtx.EntryFormModel.FindOneByUserId(ctx, userId)
	if err != nil {
		return nil, err
	}
	if latest.EffectiveCycle() == cycle {
		return latest, nil
	}
	return nil, model.ErrNotFound
}

// upsertScheduleAndAssociate 原子 upsert 进度并把它与本届报名表写回 userinfo 关联。
// schedule 不存在时创建，兼容 PR_3 之前报名、没有 schedule 的老用户重报。
func upsertScheduleAndAssociate(ctx context.Context, svcCtx *svc.ServiceContext, userId string, formID primitive.ObjectID) error {
	u, err := primitive.ObjectIDFromHex(userId)
	if err != nil {
		return err
	}

	data := &scheduleModel.Schedule{
		UserID:          u,
		EntryFormStatus: globalKey.Submitted,
		AdmissionStatus: globalKey.Registered,
	}
	res, err := svcCtx.ScheduleModel.UpsertByUserId(ctx, data)
	if mongo.IsDuplicateKeyError(err) {
		// 唯一键冲突可能是管理员刚录取了该用户，也可能是另一请求刚插入进度。
		existing, readErr := svcCtx.ScheduleModel.FindOneByUserId(ctx, userId)
		if readErr != nil && !errors.Is(readErr, scheduleModel.ErrNotFound) {
			return readErr
		}
		if readErr == nil && isAdmittedStatus(existing.AdmissionStatus) {
			return errors.New("已是正式成员，无需重复报名")
		}
		// 并发插入后不能直接关联读到的 ID。重试以递增版本，或在对方先回滚时重新创建。
		res, err = svcCtx.ScheduleModel.UpsertByUserId(ctx, data)
	}
	if err != nil {
		return err
	}

	sid, created := res.UpsertedID.(primitive.ObjectID)
	if !created {
		schedule, err := svcCtx.ScheduleModel.FindOneByUserId(ctx, userId)
		if err != nil {
			return err
		}
		sid = schedule.ID
	}
	ret, err := svcCtx.UserInfoModelClient.UpdateFormAndScheduleByID(ctx, u, formID, sid)
	if err == nil && ret.MatchedCount == 0 {
		err = errors.New("用户信息缺失，报名失败")
	}
	if err != nil && created {
		rollbackUnassociatedSchedule(ctx, svcCtx, u, sid)
	}
	return err
}

func rollbackUnassociatedSchedule(ctx context.Context, svcCtx *svc.ServiceContext, uid, sid primitive.ObjectID) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()

	info, err := svcCtx.UserInfoModelClient.FindOne(rctx, uid.Hex())
	if err != nil && !errors.Is(err, externalModel.ErrNotFound) {
		logx.WithContext(ctx).Errorf("schedule rollback check userinfo %s failed, skip delete: %v", uid.Hex(), err)
		return
	}
	if err == nil && info.ScheduleID == sid {
		return
	}
	if _, err := svcCtx.ScheduleModel.DeleteInitialSubmission(rctx, sid, uid); err != nil {
		logx.WithContext(ctx).Errorf("form submit rollback schedule %s failed: %v", sid.Hex(), err)
	}
}

func toRPCReq(userId string, req *types.CreateReq) *entryformclient.CreateReq {
	return &entryformclient.CreateReq{
		UserId:        userId,
		Avatar:        req.Avatar,
		Major:         req.Major,
		Grade:         req.Grade,
		Gender:        req.Gender,
		Phone:         req.Phone,
		Group:         req.Group,
		Reason:        req.Reason,
		Knowledge:     req.Knowledge,
		SelfIntro:     req.SelfIntro,
		ExtraQuestion: req.ExtraQuestion,
	}
}

func withCaller(ctx context.Context, userId string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, ctxData.CallerIDKey, userId)
}

// rollbackUnassociatedForm 回滚本次新建的报名表，但仅当它尚未被任何请求关联为
// 用户的 entry_form_id 时才删除。
//
// 核对 userinfo 后仍可能有另一请求复用该表，删除时必须同时检查初始提交版本。
func rollbackUnassociatedForm(ctx context.Context, svcCtx *svc.ServiceContext, userId string, formID primitive.ObjectID) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()

	userInfo, err := svcCtx.UserInfoModelClient.FindOne(rctx, userId)
	if err != nil && !errors.Is(err, externalModel.ErrNotFound) {
		logx.WithContext(ctx).Errorf("form rollback check userinfo %s failed, skip delete: %v", userId, err)
		return
	}
	if err == nil && userInfo.EntryFormID == formID {
		logx.WithContext(ctx).Infof("entry_form %s already associated, skip rollback", formID.Hex())
		return
	}
	if _, err := svcCtx.EntryFormModel.DeleteIfSubmitRev(rctx, formID, 1); err != nil {
		logx.WithContext(ctx).Errorf("form submit rollback entry_form %s failed: %v", formID.Hex(), err)
	}
}
