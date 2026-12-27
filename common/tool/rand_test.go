package tool

import (
	"strings"
	"testing"
)

func TestRandStringBytes(t *testing.T) {
	if got := RandStringBytes(0); got != "" {
		t.Fatalf("expected empty string for n=0, got %q", got)
	}
	got := RandStringBytes(32)
	if len(got) != 32 {
		t.Fatalf("expected length 32, got %d", len(got))
	}
	for _, c := range got {
		if !strings.ContainsRune(letterBytes, c) {
			t.Fatalf("unexpected character %q", c)
		}
	}
}
