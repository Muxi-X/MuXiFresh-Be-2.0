package svc

import (
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

func TestSubmissionVersionUniqueIndex(t *testing.T) {
	spec := submissionIndex()
	keys := bson.D{{Key: "user_id", Value: 1}, {Key: "assignment_id", Value: 1}, {Key: "version", Value: 1}}
	if !spec.Unique || spec.Collection != "submission" || spec.Name != "submission_user_assignment_version" || !reflect.DeepEqual(spec.Keys, keys) {
		t.Fatal(spec)
	}
}
