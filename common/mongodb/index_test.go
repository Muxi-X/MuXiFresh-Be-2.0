package mongodb

import (
	"context"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"
)

func TestKeysMatch(t *testing.T) {
	want := bson.D{{Key: "user_id", Value: 1}}

	cases := []struct {
		name string
		got  bson.D
		want bool
	}{
		{"驱动解码为 int32 时匹配", bson.D{{Key: "user_id", Value: int32(1)}}, true},
		{"驱动解码为 int64 时匹配", bson.D{{Key: "user_id", Value: int64(1)}}, true},
		{"驱动解码为 int 时匹配", bson.D{{Key: "user_id", Value: 1}}, true},
		{"降序索引不匹配", bson.D{{Key: "user_id", Value: int32(-1)}}, false},
		{"键名不同不匹配", bson.D{{Key: "other", Value: int32(1)}}, false},
		{"键数量不同不匹配", bson.D{{Key: "user_id", Value: int32(1)}, {Key: "cycle", Value: int32(1)}}, false},
	}
	for _, c := range cases {
		if got := keysMatch(c.got, want); got != c.want {
			t.Errorf("%s: keysMatch=%v, want %v", c.name, got, c.want)
		}
	}
}

func TestKeysMatch_OrderSensitive(t *testing.T) {
	// 复合索引的键顺序是语义的一部分：交换顺序应视为不匹配
	want := bson.D{{Key: "user_id", Value: 1}, {Key: "cycle", Value: 1}}
	swapped := bson.D{{Key: "cycle", Value: 1}, {Key: "user_id", Value: 1}}

	if !keysMatch(want, want) {
		t.Error("identical compound keys should match")
	}
	if keysMatch(swapped, want) {
		t.Error("swapped key order must not match")
	}
	if keysMatch(bson.D{{Key: "user_id", Value: 1}, {Key: "cycle", Value: -1}}, want) {
		t.Error("differing sort order should not match")
	}
}

// 判定必须按定义而非名字：生产 schedule 的历史索引名为 user_id_1，与期望的
// schedule_user_id 定义完全相同——必须视为"已存在"，否则 CreateOne 会因
// IndexOptionsConflict 失败，导致服务启动 panic。
func TestIndexMatches_IgnoresName(t *testing.T) {
	spec := IndexSpec{
		Collection: "schedule",
		Name:       "schedule_user_id",
		Unique:     true,
		Keys:       bson.D{{Key: "user_id", Value: 1}},
	}

	legacyNamed := &indexInfo{
		Name:   "user_id_1", // 名字不同
		Unique: true,
		Key:    bson.D{{Key: "user_id", Value: int32(1)}},
	}
	if !indexMatches(legacyNamed, spec) {
		t.Error("same definition under a different name must match")
	}
}

// 同名但定义不同（如非唯一）必须判为不一致，否则会误以为约束已建立
func TestIndexMatches_SameNameDifferentDefinition(t *testing.T) {
	spec := IndexSpec{
		Collection: "schedule",
		Name:       "schedule_user_id",
		Unique:     true,
		Keys:       bson.D{{Key: "user_id", Value: 1}},
	}

	sameNameNotUnique := &indexInfo{
		Name:   "schedule_user_id",
		Unique: false,
		Key:    bson.D{{Key: "user_id", Value: 1}},
	}
	if indexMatches(sameNameNotUnique, spec) {
		t.Error("same name with different uniqueness must not match")
	}
}

func TestIndexMatches(t *testing.T) {
	spec := IndexSpec{
		Collection: "entry_form",
		Name:       "entry_form_user_id_cycle",
		Unique:     true,
		Keys:       bson.D{{Key: "user_id", Value: 1}, {Key: "cycle", Value: 1}},
	}

	same := &indexInfo{Name: spec.Name, Unique: true, Key: bson.D{{Key: "user_id", Value: int32(1)}, {Key: "cycle", Value: int32(1)}}}
	if !indexMatches(same, spec) {
		t.Error("identical definition should match (int32 vs int normalized)")
	}

	notUnique := &indexInfo{Name: spec.Name, Unique: false, Key: bson.D{{Key: "user_id", Value: 1}, {Key: "cycle", Value: 1}}}
	if indexMatches(notUnique, spec) {
		t.Error("non-unique index must not match a unique spec")
	}

	otherKeys := &indexInfo{Name: spec.Name, Unique: true, Key: bson.D{{Key: "user_id", Value: 1}}}
	if indexMatches(otherKeys, spec) {
		t.Error("different keys must not match")
	}
}

// sparse / partialFilterExpression 会改变唯一约束的实际作用域，必须判为不一致，
// 否则会被误认为约束已建立，进而删掉旧索引导致唯一性名存实亡。
func TestIndexMatches_SparseAndPartial(t *testing.T) {
	spec := IndexSpec{
		Collection: "entry_form",
		Name:       "entry_form_user_id_cycle",
		Unique:     true,
		Keys:       bson.D{{Key: "user_id", Value: 1}, {Key: "cycle", Value: 1}},
	}

	sparse := &indexInfo{Name: spec.Name, Unique: true, Sparse: true,
		Key: bson.D{{Key: "user_id", Value: 1}, {Key: "cycle", Value: 1}}}
	if indexMatches(sparse, spec) {
		t.Error("sparse index must not match a non-sparse spec")
	}

	partial := &indexInfo{Name: spec.Name, Unique: true,
		PartialFilterExpression: bson.M{"cycle": bson.M{"$exists": true}},
		Key:                     bson.D{{Key: "user_id", Value: 1}, {Key: "cycle", Value: 1}}}
	if indexMatches(partial, spec) {
		t.Error("partial index must not match a spec without partialFilterExpression")
	}

	// 期望 sparse 时，实际 sparse 才算匹配
	sparseSpec := spec
	sparseSpec.Sparse = true
	if !indexMatches(sparse, sparseSpec) {
		t.Error("sparse index should match a sparse spec")
	}
}

func TestShouldDropLegacyEmailIndex(t *testing.T) {
	key := bson.D{{Key: "email", Value: 1}}
	want := IndexSpec{Collection: "userinfo", Name: "userinfo_email_unique", Keys: key, Unique: true, Sparse: true}
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	defer mt.Close()
	for _, tc := range []struct {
		name string
		info indexInfo
		drop bool
	}{
		{"已满足约束", indexInfo{Key: key, Unique: true, Sparse: true}, false},
		{"旧版非 sparse", indexInfo{Key: key, Unique: true}, true},
		{"非唯一", indexInfo{Key: key, Sparse: true}, true},
		{"partial", indexInfo{Key: key, Unique: true, Sparse: true, PartialFilterExpression: bson.M{"email": bson.M{"$exists": true}}}, true},
		{"同名异键", indexInfo{Key: bson.D{{Key: "other", Value: 1}}}, false},
	} {
		tc.info.Name = "email_1"
		mt.Run(tc.name, func(mt *mtest.T) {
			doc := bson.D{
				{Key: "name", Value: tc.info.Name}, {Key: "key", Value: tc.info.Key},
				{Key: "unique", Value: tc.info.Unique}, {Key: "sparse", Value: tc.info.Sparse},
			}
			if tc.info.PartialFilterExpression != nil {
				doc = append(doc, bson.E{Key: "partialFilterExpression", Value: tc.info.PartialFilterExpression})
			}
			mt.AddMockResponses(mtest.CreateCursorResponse(0, mt.DB.Name()+".userinfo", mtest.FirstBatch, doc), mtest.CreateSuccessResponse())
			if err := DropIndexIfNotMatching(context.Background(), mt.Client, mt.DB.Name(), "email_1", want); err != nil {
				mt.Fatal(err)
			}
			events := mt.GetAllStartedEvents()
			if len(events) == 0 || events[0].CommandName != "listIndexes" {
				mt.Fatal("expected index lookup")
			}
			dropped := len(events) == 2 && events[1].CommandName == "dropIndexes" && events[1].Command.Lookup("index").StringValue() == "email_1"
			if dropped != tc.drop || (!tc.drop && len(events) != 1) {
				mt.Fatalf("drop = %v, want %v, events=%v", dropped, tc.drop, events)
			}
		})
	}
}
