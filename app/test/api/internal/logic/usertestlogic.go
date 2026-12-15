package logic

import (
	"MuXiFresh-Be-2.0/app/test/api/internal/config"
	"MuXiFresh-Be-2.0/app/test/rpc/testclient"
	"MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/ctxData"
	"context"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"time"

	"MuXiFresh-Be-2.0/app/test/api/internal/svc"
	"MuXiFresh-Be-2.0/app/test/api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type UserTestLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewUserTestLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UserTestLogic {
	return &UserTestLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *UserTestLogic) UserTest(req *types.TestReq) (resp *types.TestResp, err error) {

	userId := ctxData.GetUserIdFromCtx(l.ctx)

	uid, err := primitive.ObjectIDFromHex(userId)

	if err != nil {
		return nil, err
	}

	score, c := Exam(req.Choice, l.svcCtx.Config.ExamKey)

	_, err = l.svcCtx.UserInfoClient.Update(l.ctx, &model.UserInfo{
		ID:         uid,
		TestChoice: c,
		TestResult: struct {
			LeQunXing   int64
			YouHengXing int64
			XingFenXing int64
			CongHuiXing int64
			JiaoJiXing  int64
			HuaiYiXing  int64
			WenDingXing int64
		}{
			score[0],
			score[4],
			score[3],
			score[1],
			score[5],
			score[6],
			score[2],
		},
		UpdateAt: time.Now()})
	if err != nil {
		return nil, err
	}

	testResp, err := l.svcCtx.TestClient.UserTest(l.ctx, &testclient.TestReq{
		Token: req.Authorization,
	})
	if err != nil {
		return nil, err
	}
	return &types.TestResp{
		Flag: testResp.Flag,
	}, nil
}

func Exam(choice []types.ChoiceItem, key config.ExamKey) ([7]int64, []model.ChoiceItem) {
	type Question struct {
		Number     int
		TextNumber int
		Type       string
	}
	objectArr := make([]Question, 0, len(key.QuestionNumbers))
	for index, textNumber := range key.QuestionNumbers {
		objectArr = append(objectArr, Question{
			Number:     index + 1,
			TextNumber: textNumber,
			Type:       "",
		})
	}

	dimensionByNumber := make(map[int]string)
	for _, dim := range key.Dimensions {
		for _, n := range dim.Numbers {
			dimensionByNumber[n] = dim.Type
		}
	}
	for index := range objectArr {
		objectArr[index].Type = dimensionByNumber[objectArr[index].TextNumber]
	}

	if len(choice) > len(objectArr) {
		choice = choice[:len(objectArr)]
	}

	score := [7]int64{}
	scoreIndex := map[string]int{
		"A": 0, "B": 1, "C": 2, "F": 3, "G": 4, "H": 5, "L": 6,
	}
	for index, answer := range choice {
		for _, item := range key.SpecialB {
			if item.TextNumber == objectArr[index].TextNumber && answer.Data == item.Answer {
				score[1]++
			}
		}
	}

	answerByNumber := make(map[int]string, len(key.Answers))
	for _, item := range key.Answers {
		answerByNumber[item.TextNumber] = item.Answer
	}
	for index, answer := range choice {
		trueAnswer, ok := answerByNumber[objectArr[index].TextNumber]
		if !ok {
			continue
		}
		dimScore, ok := scoreIndex[objectArr[index].Type]
		if !ok {
			continue
		}
		if answer.Data == "B" {
			score[dimScore]++
		} else if answer.Data == trueAnswer {
			score[dimScore] += 2
		}
	}

	var c []model.ChoiceItem
	for _, item := range choice {
		newItem := model.ChoiceItem{
			Number: item.Number,
			Data:   item.Data,
		}
		c = append(c, newItem)
	}
	return score, c
}
