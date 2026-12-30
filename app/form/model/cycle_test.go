package model

import (
	"testing"
	"time"
)

func TestCycleOf(t *testing.T) {
	cases := []struct {
		name string
		in   time.Time
		want string
	}{
		{"7月1日0时起为秋招", time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), "2026autumn"},
		{"6月30日为春招", time.Date(2026, 6, 30, 23, 59, 59, 0, time.UTC), "2026spring"},
		{"报名高峰9月为秋招", time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC), "2026autumn"},
		{"1月为春招", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "2026spring"},
	}
	for _, c := range cases {
		if got := CycleOf(c.in); got != c.want {
			t.Errorf("%s: CycleOf(%v)=%q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// 非 UTC 时间应按 UTC 归一到届次，避免服务器时区影响分界
func TestCycleOf_NormalizesToUTC(t *testing.T) {
	in := time.Date(2026, 7, 1, 3, 0, 0, 0, time.FixedZone("CST", 8*3600))
	if got := CycleOf(in); got != "2026spring" {
		t.Errorf("CycleOf(%v)=%q, want 2026spring (UTC 为 6/30)", in, got)
	}
}

func TestEffectiveCycle(t *testing.T) {
	// 显式 cycle 优先
	f := &EntryForm{Cycle: "2025autumn", CreateAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}
	if got := f.EffectiveCycle(); got != "2025autumn" {
		t.Errorf("explicit cycle should win, got %q", got)
	}

	// 存量数据无 cycle：按 createAt 推导
	legacy := &EntryForm{CreateAt: time.Date(2024, 9, 22, 0, 0, 0, 0, time.UTC)}
	if got := legacy.EffectiveCycle(); got != "2024autumn" {
		t.Errorf("legacy form should derive cycle from createAt, got %q", got)
	}

	// createAt 缺失的脏数据落到极早届次，等价于往届，不会与当届混淆
	dirty := &EntryForm{}
	if got := dirty.EffectiveCycle(); got == CycleOf(time.Now()) {
		t.Errorf("form without cycle/createAt must not be treated as current cycle, got %q", got)
	}
}

func TestEarly2027SpringBoundary(t *testing.T) {
	open := time.Date(2026, time.December, 30, 20, 30, 0, 0, time.FixedZone("CST", 8*3600))
	for _, tc := range []struct {
		at    time.Time
		cycle string
	}{
		{open.Add(-time.Nanosecond), "2026autumn"},
		{open, "2027spring"},
		{open.Add(time.Hour), "2027spring"},
		{time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC), "2027spring"},
		{time.Date(2027, time.July, 1, 0, 0, 0, 0, time.UTC), "2027autumn"},
		{time.Date(2027, time.December, 30, 20, 30, 0, 0, time.UTC), "2027autumn"},
	} {
		if got := CycleOf(tc.at); got != tc.cycle {
			t.Fatalf("at %v got %s, want %s", tc.at, got, tc.cycle)
		}
	}
	_, autumnEnd, _ := ReviewWindow(2026, "autumn")
	springStart, _, cycles := ReviewWindow(2027, "spring")
	if !autumnEnd.Add(time.Nanosecond).Equal(springStart) || !springStart.Equal(open) || len(cycles) != 1 || cycles[0] != "2027spring" {
		t.Fatalf("misaligned review windows: %v %v %v", autumnEnd, springStart, cycles)
	}
	allStart, _, allCycles := ReviewWindow(2027, "")
	if !allStart.Equal(open) || len(allCycles) != 2 {
		t.Fatal("year filter must include early spring")
	}
}
