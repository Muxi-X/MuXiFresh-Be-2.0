package migrate

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/common/mongodb"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// 连库测试：仅当设置了 MUXI_TEST_MONGO_URL 时运行，否则跳过（CI 默认不连库）。
// 本地验证：
//
//	docker run -d --rm -p 27017:27017 --name muxi-mongo-test mongo:7
//	$env:MUXI_TEST_MONGO_URL="mongodb://localhost:27017"; go test ./app/userauth/cmd/emailmigrate/...
func testClient(t *testing.T) (*mongo.Client, string) {
	t.Helper()
	url := os.Getenv("MUXI_TEST_MONGO_URL")
	if url == "" {
		t.Skip("set MUXI_TEST_MONGO_URL to run the emailmigrate integration test")
	}
	ctx := context.Background()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(url))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		t.Fatalf("ping: %v", err)
	}
	db := fmt.Sprintf("emailmigrate_test_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_ = client.Database(db).Drop(context.Background())
		_ = client.Disconnect(context.Background())
	})
	return client, db
}

var (
	oidOld  = primitive.NewObjectIDFromTimestamp(time.Date(2023, 9, 28, 0, 0, 0, 0, time.UTC))
	oidNew  = primitive.NewObjectIDFromTimestamp(time.Date(2023, 10, 8, 0, 0, 0, 0, time.UTC))
	oidSolo = primitive.NewObjectIDFromTimestamp(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
)

func seed(t *testing.T, client *mongo.Client, db string) {
	t.Helper()
	ui := client.Database(db).Collection("userinfo")
	ua := client.Database(db).Collection("userauth")

	mustInsert(t, ui,
		bson.M{"_id": oidOld, "email": "12345678@QQ.COM", "student_id": "S1"},
		bson.M{"_id": oidNew, "email": "12345678@qq.com", "student_id": ""},
		bson.M{"_id": oidSolo, "email": "Solo@EXAMPLE.com", "student_id": ""},
	)
	mustInsert(t, ua,
		bson.M{"_id": primitive.NewObjectID(), "userInfoID": oidOld, "email": "12345678@QQ.COM"},
		bson.M{"_id": primitive.NewObjectID(), "userInfoID": oidNew, "email": "12345678@qq.com"},
		bson.M{"_id": primitive.NewObjectID(), "userInfoID": oidSolo, "email": "Solo@EXAMPLE.com"},
	)
}

func mustInsert(t *testing.T, coll *mongo.Collection, docs ...bson.M) {
	t.Helper()
	for _, d := range docs {
		if _, err := coll.InsertOne(context.Background(), d); err != nil {
			t.Fatalf("insert %v: %v", d, err)
		}
	}
}

func getEmail(t *testing.T, coll *mongo.Collection, id primitive.ObjectID) (string, bool) {
	t.Helper()
	var doc bson.M
	if err := coll.FindOne(context.Background(), bson.M{"_id": id}).Decode(&doc); err != nil {
		t.Fatalf("find %s: %v", id.Hex(), err)
	}
	v, ok := doc["email"]
	if !ok {
		return "", false
	}
	s, _ := v.(string)
	return s, true
}

func TestRun_DryRunDoesNotMutate(t *testing.T) {
	client, db := testClient(t)
	seed(t, client, db)

	var buf bytes.Buffer
	if err := Run(context.Background(), client, db, false, &buf); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if e, _ := getEmail(t, client.Database(db).Collection("userinfo"), oidOld); e != "12345678@QQ.COM" {
		t.Fatalf("dry-run must not change data, old email=%q", e)
	}
	if !bytes.Contains(buf.Bytes(), []byte("[duplicate]")) {
		t.Fatalf("dry-run should report the duplicate group, got:\n%s", buf.String())
	}
}

func TestRun_ApplyConvergesAndEnablesUniqueIndex(t *testing.T) {
	client, db := testClient(t)
	seed(t, client, db)

	ctx := context.Background()
	ui := client.Database(db).Collection("userinfo")
	ua := client.Database(db).Collection("userauth")

	var buf bytes.Buffer
	if err := Run(ctx, client, db, true, &buf); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// keeper（较新）保留邮箱，并接收旧账号学号
	if e, ok := getEmail(t, ui, oidNew); !ok || e != "12345678@qq.com" {
		t.Fatalf("keeper email wrong: %q ok=%v", e, ok)
	}
	var keeper bson.M
	if err := ui.FindOne(ctx, bson.M{"_id": oidNew}).Decode(&keeper); err != nil {
		t.Fatal(err)
	}
	if keeper["student_id"] != "S1" {
		t.Fatalf("student_id should be migrated to keeper, got %v", keeper["student_id"])
	}

	// 旧账号邮箱被摘除（字段不存在），学号已搬走
	if _, ok := getEmail(t, ui, oidOld); ok {
		t.Fatal("old userinfo email must be unset")
	}
	var oldDoc bson.M
	if err := ui.FindOne(ctx, bson.M{"_id": oidOld}).Decode(&oldDoc); err != nil {
		t.Fatal(err)
	}
	if _, ok := oldDoc["student_id"]; ok {
		t.Fatalf("old student_id must be unset after migration, got %v", oldDoc["student_id"])
	}
	var oldAuth bson.M
	if err := ua.FindOne(ctx, bson.M{"userInfoID": oidOld}).Decode(&oldAuth); err != nil {
		t.Fatal(err)
	}
	if _, ok := oldAuth["email"]; ok {
		t.Fatal("old userauth email must be unset")
	}

	// 非重复账号域名拍平
	if e, _ := getEmail(t, ui, oidSolo); e != "Solo@example.com" {
		t.Fatalf("solo email should be flattened, got %q", e)
	}

	// 治理后唯一索引可成功创建（本 PR 的核心验证点）
	for _, spec := range []mongodb.IndexSpec{
		{Collection: "userinfo", Name: "userinfo_email_unique", Unique: true, Sparse: true, Keys: bson.D{{Key: "email", Value: 1}}},
		{Collection: "userauth", Name: "userauth_email_unique", Unique: true, Sparse: true, Keys: bson.D{{Key: "email", Value: 1}}},
	} {
		if err := mongodb.EnsureIndex(ctx, client, db, spec); err != nil {
			t.Fatalf("unique index %s should build after migration: %v", spec.Name, err)
		}
	}

	// 幂等：再跑一次结果一致
	if err := Run(ctx, client, db, true, &bytes.Buffer{}); err != nil {
		t.Fatalf("second apply should be idempotent: %v", err)
	}
	if e, _ := getEmail(t, ui, oidNew); e != "12345678@qq.com" {
		t.Fatalf("keeper email changed after second run: %q", e)
	}
}

// userauth 自身存在重复（孤儿/不一致），且 userinfo 侧并无重复邮箱时，也必须收敛，
// 否则 userauth 唯一索引建不起来（H1）。
func TestRun_ResolvesUserauthOnlyDuplicate(t *testing.T) {
	client, db := testClient(t)
	ctx := context.Background()
	ui := client.Database(db).Collection("userinfo")
	ua := client.Database(db).Collection("userauth")

	keepInfo := primitive.NewObjectIDFromTimestamp(time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC))
	orphanInfo := primitive.NewObjectIDFromTimestamp(time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC))
	// userinfo 侧：一个持有邮箱，另一个无邮箱（模拟已摘/不一致）
	mustInsert(t, ui,
		bson.M{"_id": keepInfo, "email": "dup@qq.com"},
		bson.M{"_id": orphanInfo, "student_id": "S9"},
	)
	// userauth 侧：两条同邮箱，其中一条指向无邮箱的 userinfo
	keepAuth, orphanAuth := oidOld, oidNew
	mustInsert(t, ua,
		bson.M{"_id": keepAuth, "userInfoID": keepInfo, "email": "dup@qq.com"},
		bson.M{"_id": orphanAuth, "userInfoID": orphanInfo, "email": "dup@QQ.com"},
		bson.M{"_id": oidSolo, "userInfoID": primitive.NewObjectID(), "email": "dup@QQ.COM"},
	)

	if err := Run(ctx, client, db, true, &bytes.Buffer{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got, ok := getEmail(t, ua, keepAuth); !ok || got != "dup@qq.com" {
		t.Fatalf("legal owner lost email: %q", got)
	}
	for _, id := range []primitive.ObjectID{orphanAuth, oidSolo} {
		if _, ok := getEmail(t, ua, id); ok {
			t.Fatalf("orphan %s still has email", id.Hex())
		}
	}

	for _, spec := range []mongodb.IndexSpec{
		{Collection: "userinfo", Name: "userinfo_email_unique", Unique: true, Sparse: true, Keys: bson.D{{Key: "email", Value: 1}}},
		{Collection: "userauth", Name: "userauth_email_unique", Unique: true, Sparse: true, Keys: bson.D{{Key: "email", Value: 1}}},
	} {
		if err := mongodb.EnsureIndex(ctx, client, db, spec); err != nil {
			t.Fatalf("unique index %s should build: %v", spec.Name, err)
		}
	}
}

// 治理后若仍残留规范化，verifyNoDuplicates 必须报错（阻止盲目重启导致建索引 panic）。
func TestVerifyNoDuplicates_ReportsResidual(t *testing.T) {
	client, db := testClient(t)
	ui := client.Database(db).Collection("userinfo")
	mustInsert(t, ui,
		bson.M{"_id": primitive.NewObjectID(), "email": "x@qq.com"},
		bson.M{"_id": primitive.NewObjectID(), "email": "x@qq.com"},
	)
	if err := verifyNoDuplicates(context.Background(), ui, client.Database(db).Collection("userauth"), &bytes.Buffer{}); err == nil {
		t.Fatal("verifyNoDuplicates must fail when duplicates remain")
	}
}

// 纯空白邮箱会被规范化为空串，空串在 sparse 唯一索引下仍参与唯一性 -> 必须摘除。
func TestRun_UnsetsWhitespaceOnlyEmail(t *testing.T) {
	client, db := testClient(t)
	ui := client.Database(db).Collection("userinfo")
	id := primitive.NewObjectID()
	mustInsert(t, ui, bson.M{"_id": id, "email": "   "})

	if err := Run(context.Background(), client, db, true, &bytes.Buffer{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, ok := getEmail(t, ui, id); ok {
		t.Fatal("whitespace-only email must be unset")
	}
}

// 多条显式空串不参与 scanEmailGroups，但会撞 sparse 唯一索引 -> 自检必须拒绝。
func TestVerifyNoDuplicates_RejectsMultipleEmpty(t *testing.T) {
	client, db := testClient(t)
	ui := client.Database(db).Collection("userinfo")
	mustInsert(t, ui,
		bson.M{"_id": primitive.NewObjectID(), "email": ""},
		bson.M{"_id": primitive.NewObjectID(), "email": ""},
	)
	if err := verifyNoDuplicates(context.Background(), ui, client.Database(db).Collection("userauth"), &bytes.Buffer{}); err == nil {
		t.Fatal("verifyNoDuplicates must reject multiple empty emails")
	}
}

// 生产 userinfo 上历史遗留的非 sparse 唯一索引 email_1 会阻止拍平（同值）与
// 多次摘除（null）。Run 必须先删除它，否则 apply 第一步即 E11000。
func TestRun_DropsLegacyEmailIndex(t *testing.T) {
	client, db := testClient(t)
	ctx := context.Background()
	ui := client.Database(db).Collection("userinfo")
	ua := client.Database(db).Collection("userauth")

	oidOld := primitive.NewObjectIDFromTimestamp(time.Date(2023, 9, 28, 0, 0, 0, 0, time.UTC))
	oidNew := primitive.NewObjectIDFromTimestamp(time.Date(2023, 10, 8, 0, 0, 0, 0, time.UTC))
	mustInsert(t, ui,
		bson.M{"_id": oidOld, "email": "1625089984@QQ.COM"},
		bson.M{"_id": oidNew, "email": "1625089984@qq.com"},
	)
	// 历史遗留的非 sparse 唯一索引（Mongo 默认名），大小写不同故可并存
	if _, err := ui.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "email", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("email_1"),
	}); err != nil {
		t.Fatalf("seed legacy index: %v", err)
	}

	if err := Run(ctx, client, db, true, &bytes.Buffer{}); err != nil {
		t.Fatalf("apply should drop legacy index and succeed: %v", err)
	}

	names := map[string]bool{}
	if cur, err := ui.Indexes().List(ctx); err == nil {
		defer cur.Close(ctx)
		for cur.Next(ctx) {
			var ix struct {
				Name string `bson:"name"`
			}
			_ = cur.Decode(&ix)
			names[ix.Name] = true
		}
	}
	if names["email_1"] {
		t.Fatal("legacy email_1 index must be dropped")
	}
	if e, _ := getEmail(t, ui, oidNew); e != "1625089984@qq.com" {
		t.Fatalf("keeper email wrong: %q", e)
	}
	if _, ok := getEmail(t, ui, oidOld); ok {
		t.Fatal("old email must be unset")
	}
	_ = ua
}

// 不依赖外部 MongoDB，用驱动游标验证原始邮箱、两个 ID 及 keeper 的选择。
func TestUserauthKeeper(t *testing.T) {
	older, newer, orphan := primitive.NewObjectID(), primitive.NewObjectID(), primitive.NewObjectID()
	cur, err := mongo.NewCursorFromDocuments([]interface{}{
		bson.M{"_id": oidOld, "userInfoID": newer, "email": "dup@QQ.COM"},
		bson.M{"_id": oidNew, "userInfoID": older, "email": "dup@qq.com"},
		bson.M{"_id": oidSolo, "userInfoID": orphan, "email": "dup@Qq.Com"},
		bson.M{"_id": primitive.NewObjectID(), "userInfoID": older, "email": "Dup@QQ.COM"},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := readEmailGroups(context.Background(), cur)
	if err != nil {
		t.Fatal(err)
	}
	const key = "dup@qq.com"
	docs := groups[key]
	if len(docs) != 3 || docs[0].Email != "dup@QQ.COM" || len(groups["Dup@qq.com"]) != 1 {
		t.Fatalf("unexpected groups: %+v", groups)
	}
	for _, tc := range []struct {
		owners map[primitive.ObjectID]string
		want   primitive.ObjectID
	}{
		{map[primitive.ObjectID]string{newer: key}, oidOld},
		{map[primitive.ObjectID]string{newer: key, older: key}, oidOld},
		{nil, oidSolo},
	} {
		got, err := userauthKeeper(docs, key, func(uid primitive.ObjectID) (string, error) { return tc.owners[uid], nil })
		if err != nil || got != tc.want {
			t.Fatalf("keeper = %v, %v, want %v", got, err, tc.want)
		}
	}
	// 同一 userinfo 存在多条 userauth 时保留较新的登录记录。
	sameOwner := []emailDoc{
		{ID: oidNew, UserInfoID: newer, Email: "dup@qq.com"},
		{ID: oidOld, UserInfoID: newer, Email: "dup@QQ.COM"},
	}
	got, err := userauthKeeper(sameOwner, key, func(uid primitive.ObjectID) (string, error) {
		if uid == newer {
			return key, nil
		}
		return "", nil
	})
	if err != nil || got != oidNew {
		t.Fatalf("same owner keeper = %v, %v, want %v", got, err, oidNew)
	}
}

func TestRun_UnsetsOnlyMatchingRawDomain(t *testing.T) {
	client, db := testClient(t)
	ui, ua := client.Database(db).Collection("userinfo"), client.Database(db).Collection("userauth")
	mustInsert(t, ui, bson.M{"_id": oidOld, "email": "old@qq.com"}, bson.M{"_id": oidNew, "email": "old@QQ.COM"})
	match, other := primitive.NewObjectID(), primitive.NewObjectID()
	// userauth 中没有重复组，必须由 userinfo 侧摘除旧账号的登录邮箱。
	mustInsert(t, ua, bson.M{"_id": match, "userInfoID": oidOld, "email": "old@QQ.COM"},
		bson.M{"_id": other, "userInfoID": oidOld, "email": "Old@QQ.COM"})
	if err := Run(context.Background(), client, db, true, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := getEmail(t, ua, match); ok {
		t.Fatal("uppercase domain was missed")
	}
	if email, ok := getEmail(t, ua, other); !ok || email != "Old@qq.com" {
		t.Fatalf("other email changed: %q", email)
	}
}

// 用驱动的 mock deployment 核对实际发出的 find/update，避免只验证分组逻辑。
func TestUnsetEmailsCommands(t *testing.T) {
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	defer mt.Close()
	mt.Run("只摘除旧账号下的匹配邮箱", func(mt *mtest.T) {
		old, match, other := primitive.NewObjectID(), primitive.NewObjectID(), primitive.NewObjectID()
		mt.AddMockResponses(
			mtest.CreateCursorResponse(0, mt.DB.Name()+".userauth", mtest.FirstBatch,
				bson.D{{Key: "_id", Value: match}, {Key: "userInfoID", Value: old}, {Key: "email", Value: "user@QQ.COM"}},
				bson.D{{Key: "_id", Value: other}, {Key: "userInfoID", Value: old}, {Key: "email", Value: "User@QQ.COM"}}),
			mtest.CreateSuccessResponse(bson.E{Key: "n", Value: 1}), mtest.CreateSuccessResponse(bson.E{Key: "n", Value: 1}),
		)
		if err := unsetEmails(context.Background(), mt.DB.Collection("userinfo"), mt.DB.Collection("userauth"), old, "user@qq.com", true, &bytes.Buffer{}); err != nil {
			mt.Fatal(err)
		}
		events := mt.GetAllStartedEvents()
		if len(events) != 3 || events[0].Command.Lookup("filter", "userInfoID").ObjectID() != old {
			mt.Fatalf("expected lookup by userInfoID and two writes: %v", events)
		}
		auth, info := events[1].Command, events[2].Command
		if auth.Lookup("update").StringValue() != "userauth" || auth.Lookup("updates", "0", "q", "_id").ObjectID() != match ||
			auth.Lookup("updates", "0", "q", "email").StringValue() != "user@QQ.COM" ||
			auth.Lookup("updates", "0", "u", "$unset", "email").StringValue() != "" {
			mt.Fatalf("wrong login email removed: %v", auth)
		}
		if info.Lookup("update").StringValue() != "userinfo" || info.Lookup("updates", "0", "q", "_id").ObjectID() != old {
			mt.Fatalf("wrong userinfo update: %v", info)
		}
	})
}
