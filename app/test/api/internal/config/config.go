package config

import (
	"errors"
	"fmt"

	"MuXiFresh-Be-2.0/common/infra"

	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	rest.RestConf
	Infra    infra.Config
	TestConf zrpc.RpcClientConf
	JwtAuth  struct {
		AccessSecret string
		AccessExpire int64
	}
	UserConf zrpc.RpcClientConf
	ExamKey  ExamKey
}

func (c *Config) ApplyInfra() {
	c.Infra.ApplyMiddlewares(&c.RestConf)
	c.Infra.ApplyEtcd(&c.TestConf.Etcd, &c.UserConf.Etcd)
}

// ExamDimension 描述某个维度包含的题目文本编号。
type ExamDimension struct {
	Type    string
	Numbers []int
}

// ExamAnswer 保存单题的正确答案。
type ExamAnswer struct {
	TextNumber int
	Answer     string
}

// ExamKey 是性格测试的评分答案，从 Nacos 的 test-api 配置加载，
// 不再随仓库源码公开。
type ExamKey struct {
	QuestionNumbers []int
	Dimensions      []ExamDimension
	SpecialB        []ExamAnswer
	Answers         []ExamAnswer
}

// ExamQuestionCount 是测评固定题数；配置少题会导致用户后段作答被静默丢弃。
const ExamQuestionCount = 85

var validExamDimensions = map[string]bool{
	"A": true, "B": true, "C": true, "F": true, "G": true, "H": true, "L": true,
}

func validExamOption(answer string) bool {
	return answer == "A" || answer == "B" || answer == "C"
}

// Validate 在启动阶段 fail fast，避免配置缺失或笔误时静默给出错误分数。
func (k ExamKey) Validate() error {
	if len(k.QuestionNumbers) != ExamQuestionCount {
		return fmt.Errorf("ExamKey.QuestionNumbers length = %d, want %d", len(k.QuestionNumbers), ExamQuestionCount)
	}
	if len(k.Dimensions) == 0 {
		return errors.New("ExamKey.Dimensions is empty")
	}
	for i, dim := range k.Dimensions {
		if !validExamDimensions[dim.Type] {
			return fmt.Errorf("ExamKey.Dimensions[%d].Type %q is not one of A/B/C/F/G/H/L", i, dim.Type)
		}
		if len(dim.Numbers) == 0 {
			return fmt.Errorf("ExamKey.Dimensions[%d].Numbers is empty", i)
		}
	}
	if len(k.Answers) == 0 {
		return errors.New("ExamKey.Answers is empty")
	}
	seenAnswers := make(map[int]bool, len(k.Answers))
	for i, item := range k.Answers {
		if !validExamOption(item.Answer) {
			return fmt.Errorf("ExamKey.Answers[%d].Answer %q is invalid", i, item.Answer)
		}
		if seenAnswers[item.TextNumber] {
			return fmt.Errorf("ExamKey.Answers has duplicate TextNumber %d", item.TextNumber)
		}
		seenAnswers[item.TextNumber] = true
	}
	seenSpecial := make(map[int]bool, len(k.SpecialB))
	for i, item := range k.SpecialB {
		if !validExamOption(item.Answer) {
			return fmt.Errorf("ExamKey.SpecialB[%d].Answer %q is invalid", i, item.Answer)
		}
		if seenSpecial[item.TextNumber] {
			return fmt.Errorf("ExamKey.SpecialB has duplicate TextNumber %d", item.TextNumber)
		}
		seenSpecial[item.TextNumber] = true
	}
	return nil
}
