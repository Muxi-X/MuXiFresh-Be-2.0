package main

import (
	"strings"
	"testing"
)

func TestResolveTargetExplicitDSN(t *testing.T) {
	const dsn = "mongodb://user:pass@127.0.0.1:27017/fresh"

	gotURL, gotDB, err := resolveTarget(dsn, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotURL != dsn || gotDB != "fresh" {
		t.Fatalf("unexpected target url=%q db=%q", gotURL, gotDB)
	}

	if _, gotDB, err := resolveTarget(dsn, true, "fresh"); err != nil || gotDB != "fresh" {
		t.Fatalf("matching -db should be accepted, got db=%q err=%v", gotDB, err)
	}

	if _, _, err := resolveTarget(dsn, true, "other"); err == nil || !strings.Contains(err.Error(), "冲突") {
		t.Fatalf("conflicting -db must be rejected, got %v", err)
	}
}

func TestResolveTargetExplicitEmptyDSNDoesNotFallback(t *testing.T) {
	cases := []struct {
		name string
		dsn  string
	}{
		{"empty", ""},
		{"whitespace", "   \t\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := resolveTarget(tc.dsn, true, "")
			if err == nil {
				t.Fatal("explicit empty DSN must fail instead of falling back to Nacos")
			}
			if !strings.Contains(err.Error(), "EMAILMIGRATE_DSN 已设置但不能为空") {
				t.Fatalf("unexpected error: %v", err)
			}
			if _, _, err := resolveTarget(tc.dsn, true, "fresh"); err == nil || !strings.Contains(err.Error(), "EMAILMIGRATE_DSN 已设置但不能为空") {
				t.Fatalf("explicit empty DSN with -db must fail, got %v", err)
			}
		})
	}
}

func TestResolveTargetDSNWithoutDatabase(t *testing.T) {
	const dsn = "mongodb://127.0.0.1:27017"

	gotURL, gotDB, err := resolveTarget(dsn, true, "fresh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotURL != dsn || gotDB != "fresh" {
		t.Fatalf("unexpected target url=%q db=%q", gotURL, gotDB)
	}

	if _, _, err := resolveTarget(dsn, true, ""); err == nil {
		t.Fatal("missing database name must be rejected")
	}
}

func TestResolveTargetRejectsDBFlagWithoutDSN(t *testing.T) {
	if _, _, err := resolveTarget("", false, "fresh"); err == nil || !strings.Contains(err.Error(), "-db 只能与 EMAILMIGRATE_DSN 一起使用") {
		t.Fatalf("-db without EMAILMIGRATE_DSN must be rejected, got %v", err)
	}
}
