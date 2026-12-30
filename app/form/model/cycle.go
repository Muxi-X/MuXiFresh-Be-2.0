package model

import (
	"fmt"
	"time"
)

// SpringStart is the inclusive opening boundary for a spring recruitment
// cycle. The 2027 campaign was announced early; preserve ordinary historical
// and future calendar boundaries. This exception is not a global Dec 30 rule.
func SpringStart(year int) time.Time {
	if year == 2027 {
		return time.Date(2026, time.December, 30, 12, 30, 0, 0, time.UTC) // 20:30 CST
	}
	return time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
}

// CycleOf returns the recruitment cycle selected at t. All callers, including
// ReviewWindow, share the same inclusive starts.
func CycleOf(t time.Time) string {
	t = t.UTC()
	year := t.Year()
	if !t.Before(SpringStart(year + 1)) {
		return fmt.Sprintf("%dspring", year+1)
	}
	season := "spring"
	if t.Month() >= time.July {
		season = "autumn"
	}
	return fmt.Sprintf("%d%s", year, season)
}

// ReviewWindow returns the inclusive legacy-date interval and explicit cycles
// for review and export. No season means both cycles of the recruitment year,
// not necessarily the calendar year when an early campaign starts.
func ReviewWindow(year int, season string) (time.Time, time.Time, []string) {
	autumnStart := time.Date(year, time.July, 1, 0, 0, 0, 0, time.UTC)
	spring := fmt.Sprintf("%dspring", year)
	autumn := fmt.Sprintf("%dautumn", year)
	switch season {
	case "spring":
		return SpringStart(year), autumnStart.Add(-time.Nanosecond), []string{spring}
	case "":
		return SpringStart(year), SpringStart(year + 1).Add(-time.Nanosecond), []string{spring, autumn}
	default:
		return autumnStart, SpringStart(year + 1).Add(-time.Nanosecond), []string{autumn}
	}
}

// EffectiveCycle 返回报名表的实际届次。
//
// 优先使用显式 cycle；存量数据（本次改动上线前创建）没有该字段，按 createAt
// 推导，使老数据无需迁移也能被正确判为当届或往届。createAt 缺失的脏数据会落到
// 极早年份，等价于往届，不会与当届误判为同一届。
func (f *EntryForm) EffectiveCycle() string {
	if f.Cycle != "" {
		return f.Cycle
	}
	return CycleOf(f.CreateAt)
}
