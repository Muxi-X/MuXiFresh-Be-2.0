package svc

import (
	"context"
	"time"

	"MuXiFresh-Be-2.0/common/mongodb"

	"go.mongodb.org/mongo-driver/bson"
)

func EnsureSubmissionIndex(url, db string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := mongodb.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer client.Disconnect(context.Background())
	return mongodb.EnsureIndex(ctx, client, db, submissionIndex())
}

func submissionIndex() mongodb.IndexSpec {
	return mongodb.IndexSpec{
		Collection: "submission",
		Name:       "submission_user_assignment_version",
		Unique:     true,
		Keys:       bson.D{{Key: "user_id", Value: 1}, {Key: "assignment_id", Value: 1}, {Key: "version", Value: 1}},
	}
}
