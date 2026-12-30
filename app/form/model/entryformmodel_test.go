package model

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/zeromicro/go-zero/core/stores/mon"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type formCollection struct {
	mon.Collection
	filter, update interface{}
}

func (c *formCollection) UpdateOne(_ context.Context, filter, update interface{}, _ ...*options.UpdateOptions) (*mongo.UpdateResult, error) {
	c.filter, c.update = filter, update
	return &mongo.UpdateResult{}, nil
}

func (c *formCollection) DeleteOne(_ context.Context, filter interface{}, _ ...*options.DeleteOptions) (*mongo.DeleteResult, error) {
	c.filter = filter
	return &mongo.DeleteResult{}, nil
}

func (c *formCollection) Find(_ context.Context, filter interface{}, _ ...*options.FindOptions) (*mongo.Cursor, error) {
	c.filter = filter
	return mongo.NewCursorFromDocuments(nil, nil, nil)
}

func TestSubmissionRevisionBSON(t *testing.T) {
	ctx := context.Background()
	c := &formCollection{}
	m := &customEntryFormModel{newDefaultEntryFormModel(&mon.Model{Collection: c})}
	id, uid := primitive.NewObjectID(), primitive.NewObjectID()
	if _, err := m.UpdateSubmission(ctx, &EntryForm{ID: id, UserId: uid, SubmitRev: 2, AdmissionStatus: "已转正", Major: "CS"}); err != nil {
		t.Fatal(err)
	}
	raw, err := bson.Marshal(c.update)
	if err != nil {
		t.Fatal(err)
	}
	var doc bson.M
	if err := bson.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	fields := doc["$set"].(bson.M)
	if len(fields) != 2 || fields["major"] != "CS" || fields["updateAt"] == nil || doc["$inc"].(bson.M)["submit_rev"] != int64(1) {
		t.Fatalf("unexpected submission update: %v", doc)
	}
	if _, err := m.DeleteIfSubmitRev(ctx, id, 1); err != nil || !reflect.DeepEqual(c.filter, bson.M{"_id": id, "submit_rev": int64(1)}) {
		t.Fatalf("delete filter=%v err=%v", c.filter, err)
	}
}

func TestFindByGroupFilter(t *testing.T) {
	c := &formCollection{}
	m := &customEntryFormModel{newDefaultEntryFormModel(&mon.Model{Collection: c})}
	start, end := time.Now(), time.Now().Add(time.Hour)
	if _, err := m.FindByGroup(context.Background(), "Backend", "大一", start, end, []string{"2027spring"}); err != nil {
		t.Fatal(err)
	}
	want := bson.M{"$or": bson.A{bson.M{"cycle": bson.M{"$in": []string{"2027spring"}}}, bson.M{"cycle": bson.M{"$in": bson.A{"", nil}}, "createAt": bson.M{"$gte": start, "$lte": end}}}, "group": "Backend", "grade": "大一"}
	if !reflect.DeepEqual(c.filter.(bson.D).Map(), want) {
		t.Fatalf("filter=%v", c.filter)
	}
}

func TestAdmissionUpdateMatchesLegacyAndGuardsRollback(t *testing.T) {
	c := &formCollection{}
	m := &customEntryFormModel{newDefaultEntryFormModel(&mon.Model{Collection: c})}
	id := primitive.NewObjectID()
	for _, tc := range []struct {
		old, next string
		expected  any
	}{
		{"", "已报名", bson.M{"$in": bson.A{"", nil}}},
		{"已报名", "", "已报名"},
	} {
		if _, err := m.UpdateAdmissionStatus(context.Background(), id, tc.old, tc.next); err != nil {
			t.Fatal(err)
		}
		fields := c.update.(bson.M)["$set"].(bson.M)
		if !reflect.DeepEqual(c.filter, bson.M{"_id": id, "admission_status": tc.expected}) || fields["admission_status"] != tc.next || len(fields) != 2 {
			t.Fatal(c.filter, fields)
		}
	}
}
