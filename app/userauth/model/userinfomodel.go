package model

import (
	"context"
	"github.com/zeromicro/go-zero/core/stores/mon"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"time"
)

var _ UserInfoModel = (*customUserInfoModel)(nil)

type (
	// UserInfoModel is an interface to be customized, add more methods here,
	// and implement the added methods in customUserInfoModel.
	UserInfoModel interface {
		userInfoModel
		FindByStudentID(ctx context.Context, studentID string) (*UserInfo, error)
		FindByUserIds(ctx context.Context, userIds []string) ([]*UserInfo, error)
		FindByEmail(ctx context.Context, email string) (*UserInfo, error)
		UpdateByEmail(ctx context.Context, data *UserInfo) (*mongo.UpdateResult, error)
		UpdateProfileByID(ctx context.Context, data *UserInfo) (*mongo.UpdateResult, error)
		UpdateUserTypeByEmail(ctx context.Context, email, userType string) (*mongo.UpdateResult, error)
		UpdateUserTypeByID(ctx context.Context, id primitive.ObjectID, userType string) (*mongo.UpdateResult, error)
		UpdateFormAndScheduleByID(ctx context.Context, id, formID, scheduleID primitive.ObjectID) (*mongo.UpdateResult, error)
		UpdateScheduleByID(ctx context.Context, id, scheduleID primitive.ObjectID) (*mongo.UpdateResult, error)
		UpdateStudentID(ctx context.Context, id primitive.ObjectID, studentID string) (*mongo.UpdateResult, error)
		UpdateTestByID(ctx context.Context, data *UserInfo) (*mongo.UpdateResult, error)
		UpdateEmailByID(ctx context.Context, id primitive.ObjectID, email string) (*mongo.UpdateResult, error)
		UpdateStudentIDByID(ctx context.Context, id primitive.ObjectID, studentID string) (*mongo.UpdateResult, error)
		FindByUserType(ctx context.Context, userType string) ([]*UserInfo, error)
	}

	customUserInfoModel struct {
		*defaultUserInfoModel
	}
)

// NewUserInfoModel returns a model for the mongo.
func NewUserInfoModel(url, db, collection string) UserInfoModel {
	conn := mon.MustNewModel(url, db, collection)
	return &customUserInfoModel{
		defaultUserInfoModel: newDefaultUserInfoModel(conn),
	}
}

func (m *defaultUserInfoModel) FindByStudentID(ctx context.Context, studentID string) (*UserInfo, error) {
	var data UserInfo

	err := m.conn.FindOne(ctx, &data, bson.M{"student_id": studentID})
	switch err {
	case nil:
		return &data, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

func (m *defaultUserInfoModel) FindByEmail(ctx context.Context, email string) (*UserInfo, error) {
	var data UserInfo

	err := m.conn.FindOne(ctx, &data, bson.M{"email": email})
	switch err {
	case nil:
		return &data, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

func (m *customUserInfoModel) FindByUserIds(ctx context.Context, userIds []string) ([]*UserInfo, error) {
	oids := make([]primitive.ObjectID, 0, len(userIds))
	for _, id := range userIds {
		oid, err := primitive.ObjectIDFromHex(id)
		if err != nil {
			return nil, ErrInvalidObjectId
		}
		oids = append(oids, oid)
	}

	var userInfos []*UserInfo
	err := m.conn.Find(ctx, &userInfos, bson.M{"_id": bson.M{"$in": oids}})
	switch err {
	case nil:
		return userInfos, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

// UpdateByEmail 保留给尚未切换的旧调用方；新代码应使用 UpdateUserTypeByEmail 等定向更新方法。
func (m *defaultUserInfoModel) UpdateByEmail(ctx context.Context, data *UserInfo) (*mongo.UpdateResult, error) {
	data.UpdateAt = time.Now()

	res, err := m.conn.UpdateOne(ctx, bson.M{"email": data.Email}, bson.M{"$set": data})
	return res, err
}

// 局部更新只写业务允许的字段。整结构体 $set 会把 TestResult 的零值也写回。
func (m *defaultUserInfoModel) updateFields(ctx context.Context, filter, fields bson.M) (*mongo.UpdateResult, error) {
	fields["updateAt"] = time.Now()
	return m.conn.UpdateOne(ctx, filter, bson.M{"$set": fields})
}

// 资料中的空串表示未修改，延续原有 omitempty 语义。
func (m *defaultUserInfoModel) UpdateProfileByID(ctx context.Context, data *UserInfo) (*mongo.UpdateResult, error) {
	fields := bson.M{}
	for key, value := range map[string]string{
		"avatar": data.Avatar, "nickname": data.NickName, "name": data.Name,
		"school": data.School, "qq": data.QQ,
	} {
		if value != "" {
			fields[key] = value
		}
	}
	return m.updateFields(ctx, bson.M{"_id": data.ID}, fields)
}

func (m *defaultUserInfoModel) UpdateUserTypeByEmail(ctx context.Context, email, userType string) (*mongo.UpdateResult, error) {
	return m.updateFields(ctx, bson.M{"email": email}, bson.M{"user_type": userType})
}

func (m *defaultUserInfoModel) UpdateUserTypeByID(ctx context.Context, id primitive.ObjectID, userType string) (*mongo.UpdateResult, error) {
	return m.updateFields(ctx, bson.M{"_id": id}, bson.M{"user_type": userType})
}

func (m *defaultUserInfoModel) UpdateFormAndScheduleByID(ctx context.Context, id, formID, scheduleID primitive.ObjectID) (*mongo.UpdateResult, error) {
	return m.updateFields(ctx, bson.M{"_id": id}, bson.M{"entry_form_id": formID, "schedule_id": scheduleID})
}

func (m *defaultUserInfoModel) UpdateScheduleByID(ctx context.Context, id, scheduleID primitive.ObjectID) (*mongo.UpdateResult, error) {
	return m.updateFields(ctx, bson.M{"_id": id}, bson.M{"schedule_id": scheduleID})
}

func (m *defaultUserInfoModel) UpdateStudentID(ctx context.Context, id primitive.ObjectID, studentID string) (*mongo.UpdateResult, error) {
	return m.updateFields(ctx, bson.M{"_id": id}, bson.M{"student_id": studentID})
}

func (m *defaultUserInfoModel) UpdateTestByID(ctx context.Context, data *UserInfo) (*mongo.UpdateResult, error) {
	return m.updateFields(ctx, bson.M{"_id": data.ID}, bson.M{
		"test_choice": data.TestChoice, "test_result": data.TestResult,
	})
}

func (m *defaultUserInfoModel) UpdateEmailByID(ctx context.Context, id primitive.ObjectID, email string) (*mongo.UpdateResult, error) {
	return m.updateFields(ctx, bson.M{"_id": id}, bson.M{"email": email})
}

// UpdateStudentIDByID 只更新指定账号的 student_id 字段，避免整文档 $set 把
// TestResult 等非指针结构体零值写回导致历史数据被清零。
func (m *defaultUserInfoModel) UpdateStudentIDByID(ctx context.Context, id primitive.ObjectID, studentID string) (*mongo.UpdateResult, error) {
	return m.conn.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{
		"student_id": studentID,
		"updateAt":   time.Now(),
	}})
}

func (m *defaultUserInfoModel) FindByUserType(ctx context.Context, userType string) ([]*UserInfo, error) {
	var userInfos []*UserInfo

	err := m.conn.Find(ctx, &userInfos, bson.M{"user_type": userType}, options.Find().SetSort(bson.D{{Key: "nickname", Value: 1}}))
	switch err {
	case nil:
		return userInfos, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}
