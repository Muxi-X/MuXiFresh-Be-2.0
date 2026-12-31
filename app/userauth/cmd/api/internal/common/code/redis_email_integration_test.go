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
		if err := client.client.Del(ctx, prefix+email, generationCodeKey(prefix, email), legacyUsedCodeKey(prefix, email)).Err(); err != nil {
			t.Error(err)
		}
	})
	oldGen := mustSetEmailCode(t, prefix, email, value)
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
	assertConsume(t, prefix, email, "WRONG", false)
	results := make(chan bool, 20)
	var wg sync.WaitGroup
	for i := 0; i < cap(results); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := ConsumeEmailCode(prefix, email, value)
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
	if count != 1 {
		t.Fatalf("successful concurrent consumptions: %d", count)
	}
	keys := []string{prefix + email, generationCodeKey(prefix, email), legacyUsedCodeKey(prefix, email)}
	if n, err := client.client.Exists(ctx, keys...).Result(); err != nil || n != 0 {
		t.Fatalf("consumption left state: %v %v", n, err)
	}
	assertConsume(t, prefix, email, value, false)
	// Simulate prior versions' state on real Redis: short-only code and legacy
	// restore marker. Old active codes retain the exact key and expiry.
	if err := client.client.Set(ctx, prefix+email, value, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	assertConsume(t, prefix, email, value, true)
	if err := client.client.Set(ctx, legacyUsedCodeKey(prefix, email), "old-receipt:"+value, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	assertConsume(t, prefix, email, value, false)
	gen = mustSetEmailCode(t, prefix, email, value)
	if n, err := client.client.Exists(ctx, legacyUsedCodeKey(prefix, email)).Result(); err != nil || n != 0 {
		t.Fatalf("legacy marker survived: %v %v", n, err)
	}
	// Previous release's consume script can still consume the new format after
	// rollback, and a subsequent new release won't revive its marker.
	if n, err := client.client.Eval(ctx, `
if redis.call('get', KEYS[1]) == ARGV[1] then
 local ttl = redis.call('pttl', KEYS[1])
 if ttl <= 0 then return 0 end
 redis.call('del', KEYS[1])
 redis.call('psetex', KEYS[2], ttl, ARGV[2] .. ':' .. ARGV[1])
 return 1
end
return 0`, []string{prefix + email, legacyUsedCodeKey(prefix, email)}, value, "legacy-receipt").Int(); err != nil || n != 1 {
		t.Fatalf("legacy version could not consume new value: %v %v", n, err)
	}
	assertConsume(t, prefix, email, value, false)
	gen = mustSetEmailCode(t, prefix, email, value)
	if err := DelEmailCodeIfMatch(prefix, email, value, gen); err != nil {
		t.Fatal(err)
	}
	assertConsume(t, prefix, email, value, false)
	mustSetEmailCode(t, prefix, email, value)
	if err := client.client.PExpire(ctx, prefix+email, time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	assertConsume(t, prefix, email, value, false)
}
