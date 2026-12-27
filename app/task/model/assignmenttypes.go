package model

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

type Assignment struct {
	ID        primitive.ObjectID `bson:"_id,omitempty" json:"id,omitempty"`
	TitleText string             `bson:"title,omitempty" json:"title,omitempty"`
	Group     string             `bson:"group,omitempty" json:"group,omitempty"`
	Content   string             `bson:"content,omitempty" json:"content,omitempty"`
	Urls      []string           `bson:"urls,omitempty" json:"urls,omitempty"`
	// 新增字段
	Deadline string `bson:"deadline" json:"deadline,omitempty"`
	Year     int64  `bson:"year,omitempty" json:"year,omitempty"`
	Semester string `bson:"semester,omitempty" json:"semester,omitempty"`

	UpdateAt time.Time `bson:"updateAt,omitempty" json:"updateAt,omitempty"`
	CreateAt time.Time `bson:"createAt,omitempty" json:"createAt,omitempty"`
}

const DeadlineLayout = "2006-01-02 15:04:05"

var CST = time.FixedZone("CST", 8*3600)

func ParseDeadline(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation(DeadlineLayout, value, CST)
	if err != nil || t.Format(DeadlineLayout) != value {
		return time.Time{}, errors.New("截止时间格式应为 YYYY-MM-DD HH:mm:ss")
	}
	return t, nil
}
