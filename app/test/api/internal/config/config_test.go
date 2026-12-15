package config

import (
	"testing"
)

func validExamKey() ExamKey {
	numbers := make([]int, ExamQuestionCount)
	for i := range numbers {
		numbers[i] = i + 1
	}
	return ExamKey{
		QuestionNumbers: numbers,
		Dimensions:      []ExamDimension{{Type: "A", Numbers: []int{1}}},
		Answers:         []ExamAnswer{{TextNumber: 1, Answer: "A"}},
	}
}

func TestExamKeyValidate(t *testing.T) {
	if err := validExamKey().Validate(); err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}

	cases := map[string]func(*ExamKey){
		"short questions": func(k *ExamKey) { k.QuestionNumbers = k.QuestionNumbers[:84] },
		"bad dimension":   func(k *ExamKey) { k.Dimensions[0].Type = "a" },
		"bad answer":      func(k *ExamKey) { k.Answers[0].Answer = "D" },
		"duplicate answer": func(k *ExamKey) {
			k.Answers = append(k.Answers, ExamAnswer{TextNumber: 1, Answer: "A"})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			key := validExamKey()
			mutate(&key)
			if err := key.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
