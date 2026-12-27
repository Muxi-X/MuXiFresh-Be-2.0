package model

import (
	"context"
	"github.com/zeromicro/go-zero/core/stores/mon"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"time"
)

var _ UserAuthModel = (*customUserAuthModel)(nil)

type (
	// UserAuthModel is an interface to be customized, add more methods here,
	// and implement the added methods in customUserAuthModel.
	UserAuthModel interface {
		userAuthModel
		FindOneByEmail(ctx context.Context, Email string) (*UserAuth, error)
		FindOneByUserId(ctx context.Context, userId primitive.ObjectID) (*UserAuth, error)
		UpdateByEmail(ctx context.Context, data *UserAuth) (*mongo.UpdateResult, error)
		UpgradePasswordIfMatch(ctx context.Context, email, oldPassword, newPassword string) (bool, error)
		UpdateByUserId(ctx context.Context, data *UserAuth) (*mongo.UpdateResult, error)
	}

	customUserAuthModel struct {
		*defaultUserAuthModel
	}
)

// NewUserAuthModel returns a model for the mongo.
func NewUserAuthModel(url, db, collection string) UserAuthModel {
	conn := mon.MustNewModel(url, db, collection)
	return &customUserAuthModel{
		defaultUserAuthModel: newDefaultUserAuthModel(conn),
	}
}

func (m *customUserAuthModel) UpdateByUserId(ctx context.Context, data *UserAuth) (*mongo.UpdateResult, error) {
	data.UpdateAt = time.Now()

	res, err := m.conn.UpdateOne(ctx, bson.M{"userInfoID": data.UserInfoID}, bson.M{"$set": data})

	return res, err
}

func (m *customUserAuthModel) FindOneByEmail(ctx context.Context, Email string) (*UserAuth, error) {
	var data UserAuth

	err := m.conn.FindOne(ctx, &data, bson.M{"email": Email})

	switch err {
	case nil:
		return &data, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

func (m *customUserAuthModel) FindOneByUserId(ctx context.Context, userId primitive.ObjectID) (*UserAuth, error) {
	var data UserAuth

	err := m.conn.FindOne(ctx, &data, bson.M{"userInfoID": userId})

	switch err {
	case nil:
		return &data, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

func (m *customUserAuthModel) UpdateByEmail(ctx context.Context, data *UserAuth) (*mongo.UpdateResult, error) {
	data.UpdateAt = time.Now()

	res, err := m.conn.UpdateOne(ctx, bson.M{"email": data.Email}, bson.M{"$set": data})

	return res, err
}

// UpgradePasswordIfMatch 仅在存储的旧密码仍匹配时升级为新哈希，
// 防止登录触发升级时覆盖并发改密写入的新密码。
func (m *customUserAuthModel) UpgradePasswordIfMatch(ctx context.Context, email, oldPassword, newPassword string) (bool, error) {
	res, err := m.conn.UpdateOne(ctx,
		bson.M{"email": email, "password": oldPassword},
		bson.M{"$set": bson.M{"password": newPassword, "updateAt": time.Now()}},
	)
	if err != nil {
		return false, err
	}
	return res.MatchedCount > 0, nil
}
