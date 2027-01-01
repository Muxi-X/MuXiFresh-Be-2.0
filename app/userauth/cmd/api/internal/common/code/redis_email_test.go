package code

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func withMiniredis(t *testing.T) *miniredis.Miniredis {
	t.Helper()

	server := miniredis.RunT(t)
	previousClient := redisClient
	previousEmailClient := emailRedisClient
	previousExpired := EmailCodeExpired
	redisClient = redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"})
	privateClient, err := newPrivateEmailRedis(redisClient, false)
	if err != nil {
		t.Fatal(err)
	}
	emailRedisClient = privateClient
	// 生产由 code.Load 从配置注入，测试里显式设置以模拟真实 TTL。
	EmailCodeExpired = 10
	t.Cleanup(func() {
		CloseEmailRedis()
		emailRedisClient = previousEmailClient
		redisClient = previousClient
		EmailCodeExpired = previousExpired
	})

	return server
}

func mustSetEmailCode(t *testing.T, prefix, email, value string) string {
	t.Helper()
	generation, err := SetEmailCode(prefix, email, value)
	if err != nil || generation == "" {
		t.Fatalf("set code: %v", err)
	}
	return generation
}

func assertConsume(t *testing.T, prefix, email, value string, want bool) {
	t.Helper()
	if ok, err := ConsumeEmailCode(prefix, email, value); err != nil || ok != want {
		t.Fatalf("consume: got %v, %v, want %v", ok, err, want)
	}
}

func TestVerifyEmailCodeConsumesOnce(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "set_password"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "ABCDEF")

	assertConsume(t, prefix, email, "ABCDEF", true)
	assertConsume(t, prefix, email, "ABCDEF", false)
}

func TestVerifyEmailCodeConcurrentlyConsumedOnce(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "set_password"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "ABCDEF")

	const goroutines = 8
	start := make(chan struct{})
	results := make(chan bool, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ok, err := ConsumeEmailCode(prefix, email, "ABCDEF")
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}

	close(start)
	wg.Wait()
	close(results)

	succeeded := 0
	for ok := range results {
		if ok {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatalf("exactly one concurrent verify may succeed, got %d", succeeded)
	}
}

func TestVerifyEmailCodeRejectsWrongValueWithoutConsuming(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "register"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "ABCDEF")

	assertConsume(t, prefix, email, "WRONG1", false)
	assertConsume(t, prefix, email, "ABCDEF", true)
}

func TestVerifyEmailCodeRejectsEmptyValue(t *testing.T) {
	withMiniredis(t)

	mustSetEmailCode(t, "register", "user@example.com", "ABCDEF")
	assertConsume(t, "register", "user@example.com", "", false)
}

func TestDelEmailCodeIfMatchKeepsNewerCode(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "set_password"
		email  = "user@example.com"
	)
	// 模拟并发：后一次请求已覆盖写入新码，前一次失败请求的回滚不得删除它。
	oldGeneration := mustSetEmailCode(t, prefix, email, "OLD123")
	mustSetEmailCode(t, prefix, email, "NEW123")

	if err := DelEmailCodeIfMatch(prefix, email, "OLD123", oldGeneration); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	assertConsume(t, prefix, email, "NEW123", true)
}

func TestDelEmailCodeIfMatchRemovesOwnCode(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "set_password"
		email  = "user@example.com"
	)
	generation := mustSetEmailCode(t, prefix, email, "OWN123")

	if err := DelEmailCodeIfMatch(prefix, email, "OWN123", generation); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	assertConsume(t, prefix, email, "OWN123", false)
}

func TestQuotaRollingWindow(t *testing.T) {
	withMiniredis(t)
	ctx := context.Background()
	const email = "quota@example.com"
	now := time.Unix(1000, 0)
	previousNow := quotaNow
	quotaNow = func() time.Time { return now }
	t.Cleanup(func() { quotaNow = previousNow })

	for i := 0; i < SendCodeQuota; i++ {
		if ok, err := TakeSendCodeQuota(ctx, email); err != nil || !ok {
			t.Fatalf("quota %d: %v %v", i, ok, err)
		}
		now = now.Add(time.Second)
	}
	if ok, err := TakeSendCodeQuota(ctx, email); err != nil || ok {
		t.Fatalf("quota must be exhausted: %v %v", ok, err)
	}
	now = time.Unix(1000+SendCodeQuotaPeriod, 0)
	if ok, err := TakeSendCodeQuota(ctx, email); err != nil || !ok {
		t.Fatalf("oldest slot should expire: %v %v", ok, err)
	}
	if ok, err := TakeSendCodeQuota(ctx, email); err != nil || ok {
		t.Fatalf("only oldest slot should expire: %v %v", ok, err)
	}
}

func TestQuotaConcurrentAdmission(t *testing.T) {
	withMiniredis(t)
	const email = "quota@example.com"
	var wg sync.WaitGroup
	results := make(chan bool, 20)
	for i := 0; i < cap(results); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := TakeSendCodeQuota(context.Background(), email)
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	wg.Wait()
	close(results)
	count := 0
	for ok := range results {
		if ok {
			count++
		}
	}
	if count != SendCodeQuota {
		t.Fatalf("admissions = %d, want %d", count, SendCodeQuota)
	}
}

func TestReserveSendCodeQuotaScriptIsIdempotentForSameToken(t *testing.T) {
	withMiniredis(t)
	ctx := context.Background()
	key := SendCodeQuotaPrefix + "idempotent@example.com"
	now := quotaNow().UnixMilli()

	for i := 0; i < 2; i++ {
		res, err := redisClient.EvalCtx(ctx, reserveSendCodeQuotaScript, []string{key},
			now, SendCodeQuotaPeriod*1000, 1, "fixed-token")
		if err != nil {
			t.Fatalf("reserve attempt %d: %v", i+1, err)
		}
		if v, ok := res.(int64); !ok || v != 1 {
			t.Fatalf("reserve attempt %d should be idempotent success, got %v", i+1, res)
		}
	}
	card, err := redisClient.EvalCtx(ctx, `return redis.call('zcard', KEYS[1])`, []string{key})
	if err != nil {
		t.Fatalf("zcard: %v", err)
	}
	if v, ok := card.(int64); !ok || v != 1 {
		t.Fatalf("same token must only occupy one slot, cardinality=%v", card)
	}
	res, err := redisClient.EvalCtx(ctx, reserveSendCodeQuotaScript, []string{key},
		now, SendCodeQuotaPeriod*1000, 1, "other-token")
	if err != nil {
		t.Fatalf("reserve other token: %v", err)
	}
	if v, ok := res.(int64); !ok || v != 0 {
		t.Fatalf("quota should remain exhausted for a new token, got %v", res)
	}
}

func TestExpiredQuotaTokenDoesNotBypassNewWindow(t *testing.T) {
	withMiniredis(t)
	ctx := context.Background()
	key := SendCodeQuotaPrefix + "expired-token@example.com"
	const now, window = int64(1000), int64(600000)
	check := func(at int64, token string, want int64) {
		t.Helper()
		got, err := redisClient.EvalCtx(ctx, reserveSendCodeQuotaScript, []string{key}, at, window, 2, token)
		if err != nil || got != want {
			t.Fatalf("quota at %d: %v %v, want %d", at, got, err, want)
		}
	}
	check(now, "old", 1)
	check(now+window-1, "live", 1)
	check(now+window, "old", 1)
	check(now+window, "new", 0)
}

func TestIsEmailCodeCurrentDoesNotConsumeOrExtendTTL(t *testing.T) {
	server := withMiniredis(t)
	ctx := context.Background()
	const prefix, email = "register", "user@example.com"
	check := func(value, generation string, want bool) {
		t.Helper()
		got, err := IsEmailCodeCurrent(ctx, prefix, email, value, generation)
		if err != nil || got != want {
			t.Fatalf("current check got %v, %v, want %v", got, err, want)
		}
	}
	check("first", "missing", false)
	first := mustSetEmailCode(t, prefix, email, "first")
	server.FastForward(time.Minute)
	before := server.TTL(prefix + email)
	check("first", first, true)
	check("wrong", first, false)
	check("", first, false)
	if got := server.TTL(prefix + email); got != before {
		t.Fatalf("TTL changed: %v -> %v", before, got)
	}
	newGeneration := mustSetEmailCode(t, prefix, email, "new")
	check("first", first, false)
	check("new", newGeneration, true)
	assertConsume(t, prefix, email, "new", true)
	check("new", newGeneration, false)
	expired := mustSetEmailCode(t, prefix, email, "expired")
	server.FastForward(time.Duration(EmailCodeExpired) * time.Minute)
	check("expired", expired, false)
}

func TestEmailRedisDoesNotLogSensitiveCommandArguments(t *testing.T) {
	withMiniredis(t)
	var output bytes.Buffer
	previous := logx.Reset()
	logx.SetWriter(logx.NewWriter(&output))
	t.Cleanup(func() {
		logx.Reset()
		if previous != nil {
			logx.SetWriter(previous)
		}
	})
	// Force even fast calls through the dependency's slow-log path if
	// someone accidentally switches these operations back to go-zero.
	redis.SetSlowThreshold(time.Nanosecond)
	t.Cleanup(func() { redis.SetSlowThreshold(100 * time.Millisecond) })
	// Positive control: the pinned go-zero hook really is active.
	if _, err := redisClient.Eval(`return 1`, []string{"slow-log-control"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "slow-log-control") {
		t.Fatal("slow-log positive control did not fire")
	}
	output.Reset()
	const prefix, mailbox, value = "register", "sensitive@example.com", "SECRET-123"
	ctx := context.Background()
	generation := mustSetEmailCode(t, prefix, mailbox, value)
	if ok, err := IsEmailCodeCurrent(ctx, prefix, mailbox, value, generation); err != nil || !ok {
		t.Fatalf("check: %v %v", ok, err)
	}
	assertConsume(t, prefix, mailbox, value, true)
	if err := DelEmailCodeIfMatch(prefix, mailbox, value, generation); err != nil {
		t.Fatal(err)
	}
	if ok, err := TakeSendCodeQuota(ctx, mailbox); err != nil || !ok {
		t.Fatalf("quota: %v %v", ok, err)
	}
	if strings.Contains(output.String(), mailbox) || strings.Contains(output.String(), value) || strings.Contains(output.String(), generation) {
		t.Fatal("sensitive Redis arguments were logged")
	}
}

// The short value is deliberately identical; relying on random chance here would
// hide the actual generation bug. Neither an old queued job nor its rollback may
// act on the newer request.
func TestCollidingShortCodeDoesNotMatchPreviousGeneration(t *testing.T) {
	server := withMiniredis(t)
	const prefix, email, value = "register", "collision@example.com", "SAME01"
	oldGeneration := mustSetEmailCode(t, prefix, email, value)
	server.FastForward(time.Minute)
	generation := mustSetEmailCode(t, prefix, email, value)
	if generation == oldGeneration {
		t.Fatal("issuances must have independent generations")
	}
	if ok, err := IsEmailCodeCurrent(context.Background(), prefix, email, value, oldGeneration); err != nil || ok {
		t.Fatalf("old queued job matched newer issuance: %v, %v", ok, err)
	}
	if err := DelEmailCodeIfMatch(prefix, email, value, oldGeneration); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsEmailCodeCurrent(context.Background(), prefix, email, value, generation); err != nil || !ok {
		t.Fatalf("new issuance was removed: %v, %v", ok, err)
	}
	if storedTTL, generationTTL := server.TTL(prefix+email), server.TTL(generationCodeKey(prefix, email)); storedTTL != generationTTL || storedTTL != 10*time.Minute {
		t.Fatalf("generation expiry must match code: %v vs %v", storedTTL, generationTTL)
	}
	assertConsume(t, prefix, email, value, true)
}

func TestLegacyActiveCodeAndMarkerCompatibility(t *testing.T) {
	server := withMiniredis(t)
	const prefix, email, value = "register", "legacy@example.com", "ABCDEF"
	// A legacy plain-string short code (without generation) still works.
	if err := server.Set(prefix+email, value); err != nil {
		t.Fatal(err)
	}
	server.SetTTL(prefix+email, time.Minute)
	assertConsume(t, prefix, email, value, true)
	assertConsume(t, prefix, email, value, false)
	// A historical consumed marker alone is not a live code.
	if err := server.Set(legacyUsedCodeKey(prefix, email), "old-receipt:"+value); err != nil {
		t.Fatal(err)
	}
	server.SetTTL(legacyUsedCodeKey(prefix, email), time.Minute)
	assertConsume(t, prefix, email, value, false)
	// Issuing a new code invalidates old restore markers, including for rollback.
	mustSetEmailCode(t, prefix, email, value)
	if server.Exists(legacyUsedCodeKey(prefix, email)) {
		t.Fatal("stale restore marker survived issuance")
	}
	assertConsume(t, prefix, email, value, true)
	for _, key := range []string{prefix + email, generationCodeKey(prefix, email), legacyUsedCodeKey(prefix, email)} {
		if server.Exists(key) {
			t.Fatal("consumption left state behind")
		}
	}
}

func TestConsumeEmailCodeExpired(t *testing.T) {
	server := withMiniredis(t)
	const prefix, email, value = "register", "expired@example.com", "ABCDEF"
	mustSetEmailCode(t, prefix, email, value)
	server.FastForward(time.Duration(EmailCodeExpired) * time.Minute)
	assertConsume(t, prefix, email, value, false)
}

func TestConsumeEmailCodeStorageError(t *testing.T) {
	server := withMiniredis(t)
	const prefix, email, value = "register", "error@example.com", "ABCDEF"
	mustSetEmailCode(t, prefix, email, value)
	server.SetError("ERR storage unavailable")
	if ok, err := ConsumeEmailCode(prefix, email, value); err == nil || ok {
		t.Fatalf("storage failure must not be mistaken for invalid code: %v %v", ok, err)
	}
	if ok, err := TakeSendCodeQuota(context.Background(), email); err == nil || ok {
		t.Fatalf("quota storage failure must fail closed: %v %v", ok, err)
	}
}

func TestConsumeEmailCodeRejectsKeyWithoutExpiry(t *testing.T) {
	server := withMiniredis(t)
	const prefix, email, value = "register", "legacy@example.com", "ABCDEF"
	if err := server.Set(prefix+email, value); err != nil {
		t.Fatal(err)
	}
	if ok, err := ConsumeEmailCode(prefix, email, value); err != nil || ok || server.Exists(legacyUsedCodeKey(prefix, email)) {
		t.Fatal("an active key without valid expiry must not be consumed")
	}
}
