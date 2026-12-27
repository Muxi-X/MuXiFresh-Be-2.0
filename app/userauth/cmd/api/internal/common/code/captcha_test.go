package code

import (
	"sync"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestRedisCaptchaStoreVerifyConsumesOnce(t *testing.T) {
	server := miniredis.RunT(t)
	previousConf := conf
	conf = Conf{ExpireTime: 5}
	t.Cleanup(func() { conf = previousConf })

	store := &RedisStore{
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
		KeyPrefix:   "fresh:captcha:",
	}
	if err := store.Set("img1", "1234"); err != nil {
		t.Fatalf("set captcha: %v", err)
	}

	if store.Verify("img1", "0000", true) {
		t.Fatal("wrong answer must not verify")
	}
	if !server.Exists("fresh:captcha:img1") {
		t.Fatal("wrong answer must not consume the captcha")
	}
	if !store.Verify("img1", "1234", true) {
		t.Fatal("correct answer must verify")
	}
	if store.Verify("img1", "1234", true) {
		t.Fatal("captcha must not be reusable after successful verify")
	}
}

func TestRedisCaptchaStoreVerifyConcurrentlyConsumedOnce(t *testing.T) {
	server := miniredis.RunT(t)
	previousConf := conf
	conf = Conf{ExpireTime: 5}
	t.Cleanup(func() { conf = previousConf })

	store := &RedisStore{
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
		KeyPrefix:   "fresh:captcha:",
	}
	if err := store.Set("img2", "5678"); err != nil {
		t.Fatalf("set captcha: %v", err)
	}

	const goroutines = 8
	var wg sync.WaitGroup
	results := make(chan bool, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- store.Verify("img2", "5678", true)
		}()
	}
	wg.Wait()
	close(results)

	passes := 0
	for ok := range results {
		if ok {
			passes++
		}
	}
	if passes != 1 {
		t.Fatalf("expected exactly one successful verification, got %d", passes)
	}
}

func TestRedisCaptchaVerifyWithErrorDistinguishesRedisFailure(t *testing.T) {
	server := miniredis.RunT(t)
	store := &RedisStore{
		RedisClient: redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}),
		KeyPrefix:   "fresh:captcha:",
	}
	server.Close()

	matched, err := store.verifyWithError("img3", "1234", true)
	if err == nil || matched {
		t.Fatalf("redis failure must return error, matched=%v err=%v", matched, err)
	}
}
