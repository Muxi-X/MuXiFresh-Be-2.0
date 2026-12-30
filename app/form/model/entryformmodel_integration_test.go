package model

import (
	"context"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// Run against an isolated test MongoDB, as with the emailmigrate integration tests.
func TestFindByGroupCycleIsolationIntegration(t *testing.T) {
	url := os.Getenv("MUXI_TEST_MONGO_URL")
	if url == "" {
		t.Skip("set MUXI_TEST_MONGO_URL to run the MongoDB integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(url))
	if err != nil {
		t.Fatal(err)
	}
	db := client.Database("fresh_cycle_test_" + primitive.NewObjectID().Hex())
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if err := db.Drop(cleanupCtx); err != nil {
			t.Errorf("drop isolated test database: %v", err)
		}
		_ = client.Disconnect(cleanupCtx)
	})
	if err := client.Ping(ctx, nil); err != nil {
		t.Fatal(err)
	}
	before := SpringStart(2027).Add(-time.Millisecond)
	after := SpringStart(2027).Add(time.Millisecond)
	oldExplicit, springExplicit, oldLegacy, springLegacy := primitive.NewObjectID(), primitive.NewObjectID(), primitive.NewObjectID(), primitive.NewObjectID()
	_, err = db.Collection("entryform").InsertMany(ctx, []interface{}{
		bson.M{"_id": oldExplicit, "cycle": "2026autumn", "createAt": after},
		bson.M{"_id": springExplicit, "cycle": "2027spring", "createAt": before},
		bson.M{"_id": oldLegacy, "createAt": before},
		bson.M{"_id": springLegacy, "cycle": "", "createAt": after},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := NewEntryFormModel(url, db.Name(), "entryform")
	for _, tc := range []struct {
		year   int
		season string
		want   []primitive.ObjectID
	}{
		{2026, "autumn", []primitive.ObjectID{oldExplicit, oldLegacy}},
		{2027, "spring", []primitive.ObjectID{springExplicit, springLegacy}},
	} {
		t.Run(tc.season, func(t *testing.T) {
			start, end, cycles := ReviewWindow(tc.year, tc.season)
			rows, err := m.FindByGroup(ctx, "", "", start, end, cycles)
			if err != nil {
				t.Fatal(err)
			}
			got := make(map[primitive.ObjectID]bool)
			for _, row := range rows {
				got[row.ID] = true
			}
			if len(rows) != len(tc.want) {
				t.Fatalf("got %v; want %v", got, tc.want)
			}
			for _, id := range tc.want {
				if !got[id] {
					t.Fatalf("missing %v; got %v", id, got)
				}
			}
		})
	}
}
