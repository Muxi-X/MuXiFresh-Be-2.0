package logic

import (
	"context"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/types"
	scheduleModel "MuXiFresh-Be-2.0/app/schedule/model"
	userModel "MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/globalKey"

	"github.com/xuri/excelize/v2"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

type reviewForms struct {
	model.EntryFormModel
	forms []*model.EntryForm
}

func (m *reviewForms) FindByGroup(context.Context, string, string, time.Time, time.Time, []string) ([]*model.EntryForm, error) {
	return m.forms, nil
}

type reviewSchedules struct {
	scheduleModel.ScheduleModel
	schedules []*scheduleModel.Schedule
}

func (m *reviewSchedules) FindByUserIds(context.Context, []string) ([]*scheduleModel.Schedule, error) {
	return m.schedules, nil
}

func schoolReviewSvc() *svc.ServiceContext {
	forms, schedules := &reviewForms{}, &reviewSchedules{}
	users := []*userModel.UserInfo{
		{ID: primitive.NewObjectID(), Name: "甲", School: "华师"},
		{ID: primitive.NewObjectID(), Name: "乙", School: "武大"},
		{ID: primitive.NewObjectID(), Name: "丙", School: "华师"},
	}
	for _, u := range users {
		form := &model.EntryForm{ID: primitive.NewObjectID(), UserId: u.ID, Group: "Backend"}
		u.EntryFormID = form.ID
		forms.forms = append(forms.forms, form)
		schedules.schedules = append(schedules.schedules, &scheduleModel.Schedule{ID: primitive.NewObjectID(), UserID: u.ID})
	}
	return &svc.ServiceContext{
		UserClient: &fakeUserClient{userType: globalKey.Admin}, EntryFormModel: forms, ScheduleClient: schedules,
		UserInfoModel: &fakeHistoryUserInfoModel{findByUserIdsFn: func(context.Context, []string) ([]*userModel.UserInfo, error) { return users, nil }},
	}
}

func TestGetReviewSchoolBeforePagination(t *testing.T) {
	l := NewGetReviewLogic(commentCtx(primitive.NewObjectID().Hex()), schoolReviewSvc())
	for _, tc := range []struct {
		school string
		total  int64
		name   string
	}{
		{"华师", 2, "丙"}, {"", 3, "乙"}, {"不存在", 0, ""},
	} {
		resp, err := l.GetReview(&types.GetReviewReq{Year: 2026, Group: groupAll, School: tc.school, Page: 2, PageSize: 1})
		if err != nil || resp.Total != tc.total {
			t.Fatalf("school=%q: %+v err=%v", tc.school, resp, err)
		}
		if tc.total == 0 {
			if len(resp.Rows) != 0 {
				t.Fatal(resp.Rows)
			}
		} else if len(resp.Rows) != 1 || resp.Rows[0].Name != tc.name {
			t.Fatalf("school=%q: %+v", tc.school, resp.Rows)
		}
	}
}

func TestExportReviewExcelSchool(t *testing.T) {
	l := NewExportReviewExcelLogic(commentCtx(primitive.NewObjectID().Hex()), schoolReviewSvc())
	buf, _, err := l.ExportReviewExcel(&types.ExportReviewExcelReq{Year: 2026, School: "华师", Group: groupAll})
	if err != nil {
		t.Fatal(err)
	}
	file, err := excelize.OpenReader(buf)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, sheet := range []string{"全部", "后端组"} {
		rows, err := file.GetRows(sheet)
		if err != nil || len(rows) != 3 || rows[1][0] != "甲" || rows[2][0] != "丙" || rows[1][2] != "华师" || rows[2][2] != "华师" {
			t.Fatalf("sheet=%s rows=%v err=%v", sheet, rows, err)
		}
	}
}
