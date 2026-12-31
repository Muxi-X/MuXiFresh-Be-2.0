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

func mustConsumeEmailCode(t *testing.T, prefix, email, value string) string {
	t.Helper()
	receipt := ConsumeEmailCode(prefix, email, value)
	if receipt == "" {
		t.Fatal("expected code to be consumed")
	}
	return receipt
}

func TestVerifyEmailCodeConsumesOnce(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "set_password"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "ABCDEF")

	if ConsumeEmailCode(prefix, email, "ABCDEF") == "" {
		t.Fatal("correct code must verify")
	}
	if ConsumeEmailCode(prefix, email, "ABCDEF") != "" {
		t.Fatal("code must not be reusable after a successful verify")
	}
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
			results <- ConsumeEmailCode(prefix, email, "ABCDEF") != ""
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

	if ConsumeEmailCode(prefix, email, "WRONG1") != "" {
		t.Fatal("wrong code must not verify")
	}
	if ConsumeEmailCode(prefix, email, "ABCDEF") == "" {
		t.Fatal("a wrong attempt must not consume the stored code")
	}
}

func TestVerifyEmailCodeRejectsEmptyValue(t *testing.T) {
	withMiniredis(t)

	mustSetEmailCode(t, "register", "user@example.com", "ABCDEF")
	if ConsumeEmailCode("register", "user@example.com", "") != "" {
		t.Fatal("empty submitted value must never verify")
	}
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
	if ConsumeEmailCode(prefix, email, "NEW123") == "" {
		t.Fatal("rollback of a stale code must not delete the newer code")
	}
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
	if ConsumeEmailCode(prefix, email, "OWN123") != "" {
		t.Fatal("rollback must delete the code it wrote")
	}
}

func TestRestoreEmailCodeEnablesRetry(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "register"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "ABCDEF")
	// 校验会消费掉验证码，模拟随后的业务步骤失败。
	receipt := mustConsumeEmailCode(t, prefix, email, "ABCDEF")
	if ConsumeEmailCode(prefix, email, "ABCDEF") != "" {
		t.Fatal("setup: code should already be consumed")
	}

	if err := RestoreEmailCode(prefix, email, "ABCDEF", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "ABCDEF") == "" {
		t.Fatal("restored code must verify, otherwise retry is impossible")
	}
}

func TestRestoreEmailCodeKeepsNewerCode(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "register"
		email  = "user@example.com"
	)
	// 用户消费掉旧码后重新获取了新码，恢复旧码不得覆盖它。
	mustSetEmailCode(t, prefix, email, "OLD123")
	receipt := mustConsumeEmailCode(t, prefix, email, "OLD123")
	mustSetEmailCode(t, prefix, email, "NEW123")

	if err := RestoreEmailCode(prefix, email, "OLD123", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "NEW123") == "" {
		t.Fatal("restore must not clobber a newer code")
	}
	if ConsumeEmailCode(prefix, email, "OLD123") != "" {
		t.Fatal("restore must not revive a superseded code")
	}
}

func TestRestoreEmailCodeDoesNotReviveConsumedNewerCode(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "register"
		email  = "user@example.com"
	)
	// 关键交错：旧码 OLD 消费后业务卡住；用户重新取 NEW 并成功消费；
	// 此时 OLD 的恢复不得把它写回。
	mustSetEmailCode(t, prefix, email, "OLD123")
	receipt := mustConsumeEmailCode(t, prefix, email, "OLD123")
	mustSetEmailCode(t, prefix, email, "NEW123")
	if ConsumeEmailCode(prefix, email, "NEW123") == "" {
		t.Fatal("setup: new code should verify once")
	}

	if err := RestoreEmailCode(prefix, email, "OLD123", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "OLD123") != "" {
		t.Fatal("a superseded code must never be revived")
	}
}

func TestRestoreEmailCodeDoesNotReviveAfterMarkerGone(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "register"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "OLD123")
	receipt := mustConsumeEmailCode(t, prefix, email, "OLD123")

	// 已消费标记过期/被清理后，旧码不再允许恢复。
	if _, err := redisClient.Del(usedCodeKey(prefix, email)); err != nil {
		t.Fatalf("clear used marker: %v", err)
	}

	if err := RestoreEmailCode(prefix, email, "OLD123", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "OLD123") != "" {
		t.Fatal("restore must not revive when the used marker is gone")
	}
}

func TestRestoreEmailCodeRestoresTheNewestCode(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "register"
		email  = "user@example.com"
	)
	// OLD 消费后用户重取 NEW 并消费，此时 NEW 的业务步骤同样失败，应恢复 NEW。
	mustSetEmailCode(t, prefix, email, "OLD123")
	if ConsumeEmailCode(prefix, email, "OLD123") == "" {
		t.Fatal("setup: old code should verify once")
	}
	mustSetEmailCode(t, prefix, email, "NEW123")
	receipt := mustConsumeEmailCode(t, prefix, email, "NEW123")

	if err := RestoreEmailCode(prefix, email, "NEW123", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "NEW123") == "" {
		t.Fatal("restoring the newest consumed code must enable retry")
	}
}

func TestSetEmailCodeClearsUsedMarker(t *testing.T) {
	withMiniredis(t)

	const (
		prefix = "register"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "OLD123")
	receipt := mustConsumeEmailCode(t, prefix, email, "OLD123")

	// 重新发码必须使上一代的已消费标记失效。
	mustSetEmailCode(t, prefix, email, "NEW123")
	if err := RestoreEmailCode(prefix, email, "OLD123", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "OLD123") != "" {
		t.Fatal("a new code must invalidate the previous used marker")
	}
}

func TestRestoreEmailCodeKeepsOriginalDeadline(t *testing.T) {
	server := withMiniredis(t)

	const (
		prefix = "set_password"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "ABCDEF")

	// 让码临近过期（总时长 10 分钟，推进 9 分钟，仅剩 1 分钟）。
	server.FastForward(9 * time.Minute)
	receipt := mustConsumeEmailCode(t, prefix, email, "ABCDEF")
	if err := RestoreEmailCode(prefix, email, "ABCDEF", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	secondReceipt := mustConsumeEmailCode(t, prefix, email, "ABCDEF")

	// 越过原始截止时间后，恢复出来的码必须已过期，不能续期存活。
	server.FastForward(2 * time.Minute)
	if err := RestoreEmailCode(prefix, email, "ABCDEF", secondReceipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "ABCDEF") != "" {
		t.Fatal("restored code must not outlive its original deadline")
	}
}

func TestRestoreEmailCodeFailsAfterOriginalDeadline(t *testing.T) {
	server := withMiniredis(t)

	const (
		prefix = "set_password"
		email  = "user@example.com"
	)
	mustSetEmailCode(t, prefix, email, "ABCDEF")
	receipt := mustConsumeEmailCode(t, prefix, email, "ABCDEF")

	// 消费后已过原始截止时间，恢复不得复活该码。
	server.FastForward(11 * time.Minute)
	if err := RestoreEmailCode(prefix, email, "ABCDEF", receipt); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if ConsumeEmailCode(prefix, email, "ABCDEF") != "" {
		t.Fatal("an expired code must never be revived")
	}
}

func TestReleaseSendCodeQuotaBindsReservationToken(t *testing.T) {
	withMiniredis(t)
	ctx := context.Background()
	const email = "quota-token@example.com"

	tokens := make([]string, 0, SendCodeQuota)
	for i := 0; i < SendCodeQuota; i++ {
		ok, token, err := TakeSendCodeQuota(ctx, email)
		if err != nil || !ok || token == "" {
			t.Fatalf("reserve %d failed: ok=%v token=%q err=%v", i+1, ok, token, err)
		}
		tokens = append(tokens, token)
	}
	if ok, _, err := TakeSendCodeQuota(ctx, email); err != nil || ok {
		t.Fatalf("expected quota exhausted, ok=%v err=%v", ok, err)
	}
	if err := ReleaseSendCodeQuota(ctx, email, tokens[0]); err != nil {
		t.Fatalf("release: %v", err)
	}
	// 重复归还同一预占标识不得额外释放额度。
	if err := ReleaseSendCodeQuota(ctx, email, tokens[0]); err != nil {
		t.Fatalf("duplicate release: %v", err)
	}
	if ok, _, err := TakeSendCodeQuota(ctx, email); err != nil || !ok {
		t.Fatalf("one released slot should be reusable, ok=%v err=%v", ok, err)
	}
	if ok, _, err := TakeSendCodeQuota(ctx, email); err != nil || ok {
		t.Fatalf("duplicate release must not free another slot, ok=%v err=%v", ok, err)
	}
}

func TestReleaseSendCodeQuotaOldWindowDoesNotAffectNewWindow(t *testing.T) {
	withMiniredis(t)
	ctx := context.Background()
	const email = "quota-window@example.com"

	now := time.Unix(1000, 0)
	previousNow := quotaNow
	quotaNow = func() time.Time { return now }
	t.Cleanup(func() { quotaNow = previousNow })

	oldTokens := make([]string, 0, SendCodeQuota)
	for i := 0; i < SendCodeQuota; i++ {
		ok, token, err := TakeSendCodeQuota(ctx, email)
		if err != nil || !ok {
			t.Fatalf("old window reserve %d failed: ok=%v err=%v", i+1, ok, err)
		}
		oldTokens = append(oldTokens, token)
	}

	now = now.Add(time.Duration(SendCodeQuotaPeriod+1) * time.Second)
	for i := 0; i < SendCodeQuota; i++ {
		if ok, _, err := TakeSendCodeQuota(ctx, email); err != nil || !ok {
			t.Fatalf("new window reserve %d failed: ok=%v err=%v", i+1, ok, err)
		}
	}
	// 旧窗口的迟到归还不得扣减新窗口计数。
	if err := ReleaseSendCodeQuota(ctx, email, oldTokens[0]); err != nil {
		t.Fatalf("late release: %v", err)
	}
	if ok, _, err := TakeSendCodeQuota(ctx, email); err != nil || ok {
		t.Fatalf("late release must not free new window quota, ok=%v err=%v", ok, err)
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
	if ConsumeEmailCode(prefix, email, "new") == "" {
		t.Fatal("current check consumed code")
	}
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
	receipt := mustConsumeEmailCode(t, prefix, mailbox, value)
	if err := RestoreEmailCode(prefix, mailbox, value, receipt); err != nil {
		t.Fatal(err)
	}
	if err := DelEmailCodeIfMatch(prefix, mailbox, value, generation); err != nil {
		t.Fatal(err)
	}
	if ok, token, err := TakeSendCodeQuota(ctx, mailbox); err != nil || !ok {
		t.Fatalf("quota: %v %v", ok, err)
	} else if err := ReleaseSendCodeQuota(ctx, mailbox, token); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), mailbox) || strings.Contains(output.String(), value) || strings.Contains(output.String(), generation) || strings.Contains(output.String(), receipt) {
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
	mustConsumeEmailCode(t, prefix, email, value)
}

func TestRestoreReceiptsAreBoundToExactConsumption(t *testing.T) {
	for _, resend := range []bool{true, false} {
		name := "same-generation-retry"
		if resend {
			name = "colliding-new-generation"
		}
		t.Run(name, func(t *testing.T) {
			server := withMiniredis(t)
			const prefix, email, value = "register", "collision@example.com", "SAME01"
			generation := mustSetEmailCode(t, prefix, email, value)
			firstReceipt := mustConsumeEmailCode(t, prefix, email, value)
			if resend {
				generation = mustSetEmailCode(t, prefix, email, value)
			} else if err := RestoreEmailCode(prefix, email, value, firstReceipt); err != nil {
				t.Fatal(err)
			}
			server.FastForward(time.Minute)
			secondReceipt := mustConsumeEmailCode(t, prefix, email, value)
			if firstReceipt == secondReceipt {
				t.Fatal("each consumption needs an independent receipt")
			}
			markerTTL := server.TTL(usedCodeKey(prefix, email))
			if err := RestoreEmailCode(prefix, email, value, firstReceipt); err != nil {
				t.Fatal(err)
			}
			if server.Exists(prefix+email) || server.TTL(usedCodeKey(prefix, email)) != markerTTL {
				t.Fatal("stale restore revived a later consumption or disturbed its deadline")
			}
			if err := RestoreEmailCode(prefix, email, "DIFFERENT", secondReceipt); err != nil {
				t.Fatal(err)
			}
			if server.Exists(prefix + email) {
				t.Fatal("receipt must not restore a different short value")
			}
			if err := RestoreEmailCode(prefix, email, value, secondReceipt); err != nil {
				t.Fatal(err)
			}
			if server.TTL(prefix+email) != markerTTL || server.TTL(generationCodeKey(prefix, email)) != markerTTL {
				t.Fatal("valid restore must preserve original generation and deadline")
			}
			if ok, err := IsEmailCodeCurrent(context.Background(), prefix, email, value, generation); err != nil || !ok {
				t.Fatalf("restore lost generation: %v, %v", ok, err)
			}
			mustConsumeEmailCode(t, prefix, email, value)
		})
	}
}

func TestLegacyActiveCodeRemainsConsumableAndRestorable(t *testing.T) {
	server := withMiniredis(t)
	const prefix, email, value = "register", "legacy@example.com", "ABCDEF"
	// Before this version the active code was a plain string with a TTL, no
	// generation metadata. An upgrade must not invalidate it.
	if err := server.Set(prefix+email, value); err != nil {
		t.Fatal(err)
	}
	server.SetTTL(prefix+email, time.Minute)
	receipt := mustConsumeEmailCode(t, prefix, email, value)
	if err := RestoreEmailCode(prefix, email, value, receipt); err != nil {
		t.Fatal(err)
	}
	if got, err := server.Get(prefix + email); err != nil || got != value || server.TTL(prefix+email) != time.Minute {
		t.Fatal("legacy code or deadline was lost")
	}
	if server.Exists(generationCodeKey(prefix, email)) {
		t.Fatal("legacy restoration must not invent a generation")
	}
	mustConsumeEmailCode(t, prefix, email, value)
}

func TestConsumeEmailCodeRejectsKeyWithoutExpiry(t *testing.T) {
	server := withMiniredis(t)
	const prefix, email, value = "register", "legacy@example.com", "ABCDEF"
	if err := server.Set(prefix+email, value); err != nil {
		t.Fatal(err)
	}
	if ConsumeEmailCode(prefix, email, value) != "" || server.Exists(usedCodeKey(prefix, email)) {
		t.Fatal("an active key without valid expiry must not be consumed")
	}
}
