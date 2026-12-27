package model

import (
	"context"
	"reflect"
	"testing"

	"MuXiFresh-Be-2.0/common/globalKey"

	"github.com/zeromicro/go-zero/core/stores/mon"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type scheduleCollection struct {
	mon.Collection
	filter, update interface{}
}

func (c *scheduleCollection) UpdateOne(_ context.Context, filter, update interface{}, _ ...*options.UpdateOptions) (*mongo.UpdateResult, error) {
	c.update = update
	return &mongo.UpdateResult{}, nil
}

func (c *scheduleCollection) DeleteOne(_ context.Context, filter interface{}, _ ...*options.DeleteOptions) (*mongo.DeleteResult, error) {
	c.filter = filter
	return &mongo.DeleteResult{}, nil
}

func TestScheduleSubmissionRollbackFilter(t *testing.T) {
	ctx := context.Background()
	id, uid := primitive.NewObjectID(), primitive.NewObjectID()
	c := &scheduleCollection{}
	m := newDefaultScheduleModel(&mon.Model{Collection: c})
	if _, err := m.UpsertByUserId(ctx, &Schedule{UserID: uid}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.update.(bson.M)["$inc"], bson.M{"submit_rev": int64(1)}) {
		t.Fatalf("reuse must bump revision: %v", c.update)
	}
	want := bson.M{"_id": id, "user_id": uid, "submit_rev": int64(1), "entry_form_status": globalKey.Submitted, "admission_status": globalKey.Registered}
	if _, err := m.DeleteInitialSubmission(ctx, id, uid); err != nil || !reflect.DeepEqual(c.filter, want) {
		t.Fatalf("filter=%v err=%v", c.filter, err)
	}
}
