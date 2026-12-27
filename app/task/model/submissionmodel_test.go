package model

import (
	"context"
	"reflect"
	"testing"

	"github.com/zeromicro/go-zero/core/stores/mon"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestSubmissionStatsOrder(t *testing.T) {
	p := submissionStatsPipeline(primitive.NewObjectID())
	want := bson.D{{Key: "version", Value: 1}, {Key: "_id", Value: 1}}
	if p[0][0].Key != "$match" || p[1][0].Key != "$sort" || !reflect.DeepEqual(p[1][0].Value, want) || p[2][0].Key != "$group" || !reflect.DeepEqual(p[2][0].Value.(bson.M)["status"], bson.M{"$last": "$status"}) {
		t.Fatal(p)
	}
}

func TestDeadlineCST(t *testing.T) {
	d, err := ParseDeadline("2026-01-01 08:00:00")
	if err != nil || d.UTC().Format(DeadlineLayout) != "2026-01-01 00:00:00" {
		t.Fatal(d, err)
	}
}

type latestCollection struct {
	mon.Collection
	filter, sort any
}

func (c *latestCollection) FindOne(_ context.Context, filter any, opts ...*options.FindOneOptions) (*mongo.SingleResult, error) {
	c.filter = filter
	c.sort = opts[0].Sort
	return mongo.NewSingleResultFromDocument(bson.M{"version": int64(9)}, nil, nil), nil
}

func TestLatestOrderAndScope(t *testing.T) {
	c := &latestCollection{}
	m := &customSubmissionModel{newDefaultSubmissionModel(&mon.Model{Collection: c})}
	uid, aid := primitive.NewObjectID(), primitive.NewObjectID()
	got, err := m.Latest(context.Background(), uid, aid)
	if err != nil || got.Version != 9 || !reflect.DeepEqual(c.filter, bson.M{"user_id": uid, "assignment_id": aid}) || !reflect.DeepEqual(c.sort, bson.D{{Key: "version", Value: -1}}) {
		t.Fatal(got, c, err)
	}
}
