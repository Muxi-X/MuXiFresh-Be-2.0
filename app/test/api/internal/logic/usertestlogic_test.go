package logic

import (
	"testing"

	"MuXiFresh-Be-2.0/app/test/api/internal/config"
	"MuXiFresh-Be-2.0/app/test/api/internal/types"
)

func testExamKey(questionCount int) config.ExamKey {
	numbers := make([]int, questionCount)
	for i := range numbers {
		numbers[i] = i + 1
	}
	return config.ExamKey{
		QuestionNumbers: numbers,
		Dimensions: []config.ExamDimension{
			{Type: "A", Numbers: []int{1, 2}},
		},
		Answers: []config.ExamAnswer{
			{TextNumber: 1, Answer: "A"},
		},
	}
}

func TestExamTruncatesOverlongChoice(t *testing.T) {
	choice := make([]types.ChoiceItem, 100)
	for i := range choice {
		choice[i] = types.ChoiceItem{Number: int64(i + 1), Data: "A"}
	}

	_, c := Exam(choice, testExamKey(85))

	if len(c) != 85 {
		t.Fatalf("expected choice truncated to 85, got %d", len(c))
	}
}

func TestExamKeepsNormalChoice(t *testing.T) {
	choice := make([]types.ChoiceItem, 5)
	for i := range choice {
		choice[i] = types.ChoiceItem{Number: int64(i + 1), Data: "A"}
	}

	_, c := Exam(choice, testExamKey(5))

	if len(c) != 5 {
		t.Fatalf("expected 5 choices unchanged, got %d", len(c))
	}
}

func TestExamScoresFromConfiguredKey(t *testing.T) {
	key := config.ExamKey{
		QuestionNumbers: []int{10, 20},
		Dimensions:      []config.ExamDimension{{Type: "A", Numbers: []int{10}}},
		SpecialB:        []config.ExamAnswer{{TextNumber: 20, Answer: "C"}},
		Answers:         []config.ExamAnswer{{TextNumber: 10, Answer: "A"}},
	}
	choice := []types.ChoiceItem{
		{Number: 1, Data: "A"},
		{Number: 2, Data: "C"},
	}

	score, _ := Exam(choice, key)
	if score[0] != 2 || score[1] != 1 {
		t.Fatalf("unexpected score: %v", score)
	}
}
