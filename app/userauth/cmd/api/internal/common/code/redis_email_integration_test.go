package code

import (
	"context"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

// TestEmailCodeRealRedisGeneration is an opt-in smoke test for the exact Lua
// scripts on a dedicated local Redis server, rather than a production service.
// TEST_EMAIL_REDIS_ADDR should point to a disposable loopback listener.
func TestEmailCodeRealRedisGeneration(t *testing.T) {
	addr := os.Getenv("TEST_EMAIL_REDIS_ADDR")
	if addr == "" {
		t.Skip("TEST_EMAIL_REDIS_ADDR is not set")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("integration test requires a numeric loopback Redis address")
	}
	client, err := newPrivateEmailRedis(redis.MustNewRedis(redis.RedisConf{Host: addr, Type: "node"}), false)
	if err != nil {
		t.Fatal(err)
	}
	previous, previousTTL := emailRedisClient, EmailCodeExpired
	emailRedisClient, EmailCodeExpired = client, 1
	t.Cleanup(func() {
		CloseEmailRedis()
		emailRedisClient, EmailCodeExpired = previous, previousTTL
	})
	id, err := newRandomToken()
	if err != nil {
		t.Fatal(err)
	}
	const prefix, value = "register", "SAME01"
	email := id + "@example.invalid"
	ctx := context.Background()
	t.Cleanup(func() {
		if err := client.client.Del(ctx, prefix+email, generationCodeKey(prefix, email), usedCodeKey(prefix, email)).Err(); err != nil {
			t.Error(err)
		}
	})
	oldGen := mustSetEmailCode(t, prefix, email, value)
	oldReceipt := mustConsumeEmailCode(t, prefix, email, value)
	gen := mustSetEmailCode(t, prefix, email, value)
	if ok, err := IsEmailCodeCurrent(ctx, prefix, email, value, oldGen); err != nil || ok {
		t.Fatalf("stale generation matched: %v %v", ok, err)
	}
	if err := DelEmailCodeIfMatch(prefix, email, value, oldGen); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsEmailCodeCurrent(ctx, prefix, email, value, gen); err != nil || !ok {
		t.Fatalf("latest generation was erased: %v %v", ok, err)
	}
	if receipt := ConsumeEmailCode(prefix, email, "WRONG"); receipt != "" {
		t.Fatal("wrong code was consumed")
	}
	results := make(chan string, 20)
	var wg sync.WaitGroup
	for i := 0; i < cap(results); i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- ConsumeEmailCode(prefix, email, value) }()
	}
	wg.Wait()
	close(results)
	var receipt string
	for result := range results {
		if result != "" {
			if receipt != "" {
				t.Fatal("duplicate successful consumption")
			}
			receipt = result
		}
	}
	if receipt == "" {
		t.Fatal("no successful concurrent consumption")
	}
	if err := RestoreEmailCode(prefix, email, value, oldReceipt); err != nil {
		t.Fatal(err)
	}
	if received := ConsumeEmailCode(prefix, email, value); received != "" {
		t.Fatal("stale receipt revived latest consumed code")
	}
	before, err := client.client.PTTL(ctx, usedCodeKey(prefix, email)).Result()
	if err != nil || before <= 0 {
		t.Fatalf("bad marker TTL: %v %v", before, err)
	}
	if err := RestoreEmailCode(prefix, email, value, receipt); err != nil {
		t.Fatal(err)
	}
	after, err := client.client.PTTL(ctx, prefix+email).Result()
	if err != nil || after <= 0 || after > before+time.Millisecond {
		t.Fatalf("restoration extended TTL: %v -> %v (%v)", before, after, err)
	}
	if ok, err := IsEmailCodeCurrent(ctx, prefix, email, value, gen); err != nil || !ok {
		t.Fatalf("restoration lost generation: %v %v", ok, err)
	}
	if err := DelEmailCodeIfMatch(prefix, email, value, gen); err != nil {
		t.Fatal(err)
	}
	if receipt := ConsumeEmailCode(prefix, email, value); receipt != "" {
		t.Fatal("matching rollback left code active")
	}
}
