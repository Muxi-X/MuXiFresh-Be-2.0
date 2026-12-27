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

type captureCollection struct {
	mon.Collection
	filter, update interface{}
}

func (c *captureCollection) UpdateOne(_ context.Context, filter, update interface{}, _ ...*options.UpdateOptions) (*mongo.UpdateResult, error) {
	c.filter, c.update = filter, update
	return &mongo.UpdateResult{MatchedCount: 1}, nil
}

func bsonDoc(t *testing.T, v interface{}) bson.M {
	t.Helper()
	raw, err := bson.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var doc bson.M
	if err := bson.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestUserInfoPartialUpdates(t *testing.T) {
	ctx := context.Background()
	c := &captureCollection{}
	m := newDefaultUserInfoModel(&mon.Model{Collection: c})
	id, form, schedule := primitive.NewObjectID(), primitive.NewObjectID(), primitive.NewObjectID()
	byID := bson.M{"_id": id}
	data := &UserInfo{ID: id, Name: "张三", School: "华师", UserType: "admin", Email: "a@example.com",
		TestChoice: []ChoiceItem{{Number: 1, Data: "B"}}}
	data.TestResult.LeQunXing = 12
	saved := bson.M{}

	// 真实序列化驱动收到的更新，逐次应用 $set，确保先保存的成绩不受后续操作影响。
	check := func(filter, want bson.M) {
		t.Helper()
		if !reflect.DeepEqual(bsonDoc(t, c.filter), filter) {
			t.Fatalf("filter = %v, want %v", c.filter, filter)
		}
		update := bsonDoc(t, c.update)
		set, ok := update["$set"].(bson.M)
		if !ok || len(update) != 1 {
			t.Fatalf("unexpected update: %v", update)
		}
		if at, ok := set["updateAt"].(primitive.DateTime); !ok || at == 0 {
			t.Fatalf("missing updateAt: %v", set)
		}
		delete(set, "updateAt")
		if !reflect.DeepEqual(set, bsonDoc(t, want)) {
			t.Fatalf("$set = %v, want %v", set, want)
		}
		for k, v := range set {
			saved[k] = v
		}
		if saved["test_result"].(bson.M)["lequnxing"] != int64(12) {
			t.Fatalf("lost test result: %v", saved)
		}
		c.filter, c.update = nil, nil
	}

	m.UpdateTestByID(ctx, data)
	check(byID, bson.M{"test_result": data.TestResult, "test_choice": data.TestChoice})
	m.UpdateProfileByID(ctx, data)
	check(byID, bson.M{"name": "张三", "school": "华师"})
	m.UpdateProfileByID(ctx, &UserInfo{ID: id, Avatar: "a", NickName: "n", QQ: "q"})
	check(byID, bson.M{"avatar": "a", "nickname": "n", "qq": "q"})
	m.UpdateProfileByID(ctx, &UserInfo{ID: id})
	check(byID, bson.M{})
	m.UpdateUserTypeByEmail(ctx, data.Email, "normal")
	check(bson.M{"email": data.Email}, bson.M{"user_type": "normal"})
	m.UpdateUserTypeByID(ctx, id, "admin")
	check(byID, bson.M{"user_type": "admin"})
	m.UpdateFormAndScheduleByID(ctx, id, form, schedule)
	check(byID, bson.M{"entry_form_id": form, "schedule_id": schedule})
	m.UpdateScheduleByID(ctx, id, schedule)
	check(byID, bson.M{"schedule_id": schedule})
	m.UpdateStudentID(ctx, id, "123")
	check(byID, bson.M{"student_id": "123"})
	m.UpdateEmailByID(ctx, id, data.Email)
	check(byID, bson.M{"email": data.Email})
}
