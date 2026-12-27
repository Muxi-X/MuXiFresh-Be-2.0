package tool

import (
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"
)

func TestHashPasswordAndVerify(t *testing.T) {
	hashed, err := HashPassword("secret-pass")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if hashed == "secret-pass" || isBcryptHash(hashed) == false {
		t.Fatalf("expected bcrypt hash, got %q", hashed)
	}

	match, needsUpgrade, err := VerifyPassword(hashed, "secret-pass")
	if err != nil || !match || needsUpgrade {
		t.Fatalf("expected match without upgrade, got match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}

	match, _, err = VerifyPassword(hashed, "wrong-pass")
	if err != nil || match {
		t.Fatalf("expected mismatch, got match=%v err=%v", match, err)
	}
}

func TestVerifyLegacyMD5NeedsUpgrade(t *testing.T) {
	sum := md5.Sum([]byte("legacy-pass"))
	legacy := hex.EncodeToString(sum[:])

	match, needsUpgrade, err := VerifyPassword(legacy, "legacy-pass")
	if err != nil || !match || !needsUpgrade {
		t.Fatalf("expected legacy match with upgrade, got match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}

	match, needsUpgrade, err = VerifyPassword(legacy, "other-pass")
	if err != nil || match || needsUpgrade {
		t.Fatalf("expected legacy mismatch, got match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}
}

func TestPasswordLengthLimit(t *testing.T) {
	if PasswordTooLong(strings.Repeat("a", 72)) {
		t.Fatal("72 bytes must be accepted")
	}
	if !PasswordTooLong(strings.Repeat("a", 73)) {
		t.Fatal("73 bytes must be rejected")
	}
}

func TestBcryptRejectsPasswordOver72Bytes(t *testing.T) {
	password := strings.Repeat("a", 72)
	hashed, err := HashPassword(password)
	if err != nil {
		t.Fatalf("hash 72-byte password: %v", err)
	}
	if match, _, err := VerifyPassword(hashed, password); err != nil || !match {
		t.Fatalf("72-byte password should match, match=%v err=%v", match, err)
	}
	if match, _, err := VerifyPassword(hashed, password+"x"); err != nil || match {
		t.Fatalf("password longer than 72 bytes must not match, match=%v err=%v", match, err)
	}
}

func TestVerifyCorruptBcryptHashDoesNotError(t *testing.T) {
	match, needsUpgrade, err := VerifyPassword("$2a$10$short", "anything")
	if err != nil || match || needsUpgrade {
		t.Fatalf("corrupt hash should be a normal mismatch, got match=%v upgrade=%v err=%v", match, needsUpgrade, err)
	}
}
