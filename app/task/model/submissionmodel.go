package model

import (
	"context"

	"github.com/zeromicro/go-zero/core/stores/mon"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

var _ SubmissionModel = (*customSubmissionModel)(nil)

type (
	// SubmissionModel is an interface to be customized, add more methods here,
	// and implement the added methods in customSubmissionModel.
	SubmissionModel interface {
		submissionModel
		FindByUserIdAndAssignmentID(ctx context.Context, userId, assignmentID string) ([]*Submission, error)
		FindByAssignmentID(ctx context.Context, assignmentID string) ([]*SubmissionStats, error)
		Latest(ctx context.Context, userID, assignmentID primitive.ObjectID) (*Submission, error)
	}

	customSubmissionModel struct {
		*defaultSubmissionModel
	}
)

// NewSubmissionModel returns a model for the mongo.
func NewSubmissionModel(url, db, collection string) SubmissionModel {
	conn := mon.MustNewModel(url, db, collection)
	return &customSubmissionModel{
		defaultSubmissionModel: newDefaultSubmissionModel(conn),
	}
}

func (m *customSubmissionModel) FindByUserIdAndAssignmentID(ctx context.Context, userId, assignmentID string) ([]*Submission, error) {
	uid, err := primitive.ObjectIDFromHex(userId)
	if err != nil {
		return nil, err
	}
	aid, err := primitive.ObjectIDFromHex(assignmentID)
	if err != nil {
		return nil, err
	}
	var submissions []*Submission
	err = m.conn.Find(ctx, &submissions, bson.M{"user_id": uid, "assignment_id": aid}, options.Find().SetSort(bson.D{{Key: "version", Value: 1}}))
	switch err {
	case nil:
		return submissions, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

func (m *customSubmissionModel) FindByAssignmentID(ctx context.Context, assignmentID string) ([]*SubmissionStats, error) {
	var submissionStats []*SubmissionStats
	aid, err := primitive.ObjectIDFromHex(assignmentID)
	if err != nil {
		return nil, err
	}
	pipeline := submissionStatsPipeline(aid)
	err = m.conn.Aggregate(ctx, &submissionStats, pipeline)
	switch err {
	case nil:
		return submissionStats, nil
	case mon.ErrNotFound:
		return nil, ErrNotFound
	default:
		return nil, err
	}
}

func submissionStatsPipeline(aid primitive.ObjectID) mongo.Pipeline {
	return mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"assignment_id": aid}}},
		{{Key: "$sort", Value: bson.D{{Key: "version", Value: 1}, {Key: "_id", Value: 1}}}},
		{{Key: "$group", Value: bson.M{
			"_id":         "$user_id",
			"status":      bson.M{"$last": "$status"},
			"version_num": bson.M{"$sum": 1},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	}
}

// Latest 利用唯一索引倒序读取最高版本，删除过旧版本也不会产生计数偏差。
func (m *customSubmissionModel) Latest(ctx context.Context, userID, assignmentID primitive.ObjectID) (*Submission, error) {
	var latest Submission
	err := m.conn.FindOne(ctx, &latest, bson.M{"user_id": userID, "assignment_id": assignmentID}, options.FindOne().SetSort(bson.D{{Key: "version", Value: -1}}))
	if err != nil {
		return nil, err
	}
	return &latest, nil
}
