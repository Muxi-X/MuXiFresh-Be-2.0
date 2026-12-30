package model

import (
	"context"
	"errors"
	"time"

	"github.com/zeromicro/go-zero/core/stores/mon"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

var _ EntryFormModel = (*customEntryFormModel)(nil)

type (
	// EntryFormModel is an interface to be customized, add more methods here,
	// and implement the added methods in customEntryFormModel.
	EntryFormModel interface {
		entryFormModel
		UpdateAdmissionStatus(ctx context.Context, id primitive.ObjectID, expected, status string) (*mongo.UpdateResult, error)
		// InsertReturnID 用调用方传入的 now 作为创建时间与届次来源，
		// 保证与提交时的截止校验取同一时刻，避免跨越 7/1 分界时校验届次与落库届次不一致。
		InsertReturnID(ctx context.Context, data *EntryForm, now time.Time) (interface{}, error)
		UpdateSubmission(ctx context.Context, data *EntryForm) (*mongo.UpdateResult, error)
		DeleteIfSubmitRev(ctx context.Context, id primitive.ObjectID, expectedRev int64) (int64, error)
		// FindOneByUserId 返回该用户最新一届（createAt 最大）的报名表。
		// 同一用户跨届可存在多份表，故必须排序后再取，否则可能取到往届。
		FindOneByUserId(ctx context.Context, userId string) (*EntryForm, error)
		// FindByUserIdAndCycle 返回指定用户在指定届次的报名表；无则 ErrNotFound。
		FindByUserIdAndCycle(ctx context.Context, userId, cycle string) (*EntryForm, error)
		FindByGroup(ctx context.Context, group, grade string, startDate time.Time, endDate time.Time, cycles []string) ([]*EntryForm, error)
		// SetInterviewComment 以乐观锁方式只更新面评字段、最后修改人/时间与版本号，不触碰报名表其它字段；
		// 空串可清空面评。仅当当前版本等于 expectedRev 时才写入。
		// at 为本次写入时间（由调用方提供，保证与审计日志同一时刻）；
		// 返回写入后的版本号与是否命中：matched=false 表示版本冲突或文档不存在，由调用方读回区分。
		SetInterviewComment(ctx context.Context, formID string, comment string, expectedRev int64, operatorID primitive.ObjectID, at time.Time) (newRev int64, matched bool, err error)
	}

	customEntryFormModel struct {
		*defaultEntryFormModel
	}
)

// NewEntryFormModel returns a model for the mongo.
func NewEntryFormModel(url, db, collection string) EntryFormModel {
	conn := mon.MustNewModel(url, db, collection)
	return &customEntryFormModel{
		defaultEntryFormModel: newDefaultEntryFormModel(conn),
	}
}

func (m *defaultEntryFormModel) InsertReturnID(ctx context.Context, data *EntryForm, now time.Time) (interface{}, error) {
	if data.ID.IsZero() {
		data.ID = primitive.NewObjectID()
		data.CreateAt = now
		data.UpdateAt = now
		// 届次与 CreateAt 必须同一时刻推导，否则跨越 7/1 分界时二者会不一致
		data.Cycle = CycleOf(now)
	}

	id, err := m.conn.InsertOne(ctx, data)
	if err != nil {
		return nil, err
	}
	return id.InsertedID, nil
}

// 复用报名表与递增版本必须是一次写入。submit_rev 只由 $inc 修改，
// 老表缺少该字段时 MongoDB 会自动从 0 开始递增。
func (m *customEntryFormModel) UpdateSubmission(ctx context.Context, data *EntryForm) (*mongo.UpdateResult, error) {
	filter := bson.M{"_id": data.ID, "user_id": data.UserId}
	fields := *data
	fields.ID, fields.UserId = primitive.NilObjectID, primitive.NilObjectID
	fields.SubmitRev = 0
	fields.AdmissionStatus = ""
	fields.UpdateAt = time.Now()
	return m.conn.UpdateOne(ctx, filter, bson.M{
		"$set": fields,
		"$inc": bson.M{"submit_rev": int64(1)},
	})
}

func (m *customEntryFormModel) DeleteIfSubmitRev(ctx context.Context, id primitive.ObjectID, expectedRev int64) (int64, error) {
	return m.conn.DeleteOne(ctx, bson.M{"_id": id, "submit_rev": expectedRev})
}

func (m *customEntryFormModel) FindOneByUserId(ctx context.Context, userId string) (*EntryForm, error) {
	oid, err := primitive.ObjectIDFromHex(userId)
	if err != nil {
		return nil, ErrInvalidObjectId
	}

	var data EntryForm

	// 跨届多表时取最新一届（createAt 倒序），保证作业组别校验/判交表口径基于当届
	err = m.conn.FindOne(ctx, &data, bson.M{"user_id": oid},
		options.FindOne().SetSort(bson.D{{Key: "createAt", Value: -1}}))
	switch err {
	case nil:
		return &data, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

// FindByUserIdAndCycle 返回指定用户在指定届次的报名表；无则 ErrNotFound。
func (m *customEntryFormModel) FindByUserIdAndCycle(ctx context.Context, userId, cycle string) (*EntryForm, error) {
	oid, err := primitive.ObjectIDFromHex(userId)
	if err != nil {
		return nil, ErrInvalidObjectId
	}

	var data EntryForm

	err = m.conn.FindOne(ctx, &data, bson.M{"user_id": oid, "cycle": cycle})
	switch err {
	case nil:
		return &data, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

// FindByGroup 按时间窗口与可选条件查询报名表。
func (m *customEntryFormModel) FindByGroup(ctx context.Context, group, grade string, startDate time.Time, endDate time.Time, cycles []string) ([]*EntryForm, error) {
	var entryForms []*EntryForm
	filter := bson.D{}
	//必选
	// Explicit cycles take precedence; date matching only applies to legacy
	// documents without a cycle. This preserves already-classified forms if
	// an opening boundary changes.
	filter = append(filter, bson.E{Key: "$or", Value: bson.A{
		bson.M{"cycle": bson.M{"$in": cycles}},
		bson.M{"cycle": bson.M{"$in": bson.A{"", nil}}, "createAt": bson.M{"$gte": startDate, "$lte": endDate}},
	}})
	//可选项
	if grade != "" {
		filter = append(filter, bson.E{Key: "grade", Value: grade})
	}
	if group != "" {
		filter = append(filter, bson.E{Key: "group", Value: group})
	}
	err := m.conn.Find(ctx, &entryForms, filter, options.Find().SetSort(bson.D{{Key: "name", Value: 1}}))

	switch err {
	case nil:
		return entryForms, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

// SetInterviewComment 用显式 $set 只写面评与最后修改人/时间，避免复用 Update 时把整个结构体
// 写回而误触其它字段；用 bson.M 而非结构体，空串也会被写入，所以可以清空面评。
// 过滤条件带上 interviewCommentRev 做 CAS，命中才 $inc +1，从而拒绝基于旧版本的覆盖写。
// expectedRev 为 0 时要额外匹配「字段不存在」的老文档——Mongo 的 {field: 0} 不匹配缺失字段。
// 返回写入后的版本号与是否命中（未命中时版本号无意义，由调用方读回区分不存在/冲突）。
func (m *customEntryFormModel) SetInterviewComment(ctx context.Context, formID string, comment string, expectedRev int64, operatorID primitive.ObjectID, at time.Time) (int64, bool, error) {
	oid, err := primitive.ObjectIDFromHex(formID)
	if err != nil {
		return 0, false, ErrInvalidObjectId
	}

	filter := bson.M{"_id": oid}
	if expectedRev == 0 {
		filter["$or"] = []bson.M{
			{"interviewCommentRev": int64(0)},
			{"interviewCommentRev": bson.M{"$exists": false}},
		}
	} else {
		filter["interviewCommentRev"] = expectedRev
	}

	res, err := m.conn.UpdateOne(ctx, filter,
		bson.M{
			"$set": bson.M{
				"interviewComment":   comment,
				"interviewCommentBy": operatorID,
				"interviewCommentAt": at,
			},
			"$inc": bson.M{"interviewCommentRev": 1},
		})
	if err != nil {
		return 0, false, err
	}
	if res.MatchedCount == 0 {
		return 0, false, nil
	}
	return expectedRev + 1, true, nil
}

// 只写录取状态，并用旧值保护并发审阅与失败补偿。老文档可能缺少该字段。
func (m *customEntryFormModel) UpdateAdmissionStatus(ctx context.Context, id primitive.ObjectID, expected, status string) (*mongo.UpdateResult, error) {
	filter := bson.M{"_id": id, "admission_status": expected}
	if expected == "" {
		filter["admission_status"] = bson.M{"$in": bson.A{"", nil}}
	}
	return m.conn.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"admission_status": status, "updateAt": time.Now()}})
}

// OptionalEntryForm 仅用于展示附加资料，缺表时保留成员，其他错误仍返回。
func OptionalEntryForm(ctx context.Context, forms EntryFormModel, id primitive.ObjectID) (*EntryForm, error) {
	if id.IsZero() {
		return &EntryForm{}, nil
	}
	form, err := forms.FindOne(ctx, id.Hex())
	if errors.Is(err, ErrNotFound) {
		return &EntryForm{}, nil
	}
	return form, err
}
