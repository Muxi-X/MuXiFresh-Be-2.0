package code

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

const (
	// Keep the old short-code format and clear any legacy restore marker.
	setEmailCodeScript = `
redis.call('setex', KEYS[1], ARGV[2], ARGV[1])
redis.call('setex', KEYS[2], ARGV[2], ARGV[3])
redis.call('del', KEYS[3])
return 1`

	// Compare and delete atomically. A valid legacy short-code key without
	// generation metadata can also be consumed. No receipt or restore state.
	consumeEmailCodeScript = `
if redis.call('get', KEYS[1]) == ARGV[1] and redis.call('pttl', KEYS[1]) > 0 then
	redis.call('del', KEYS[1], KEYS[2], KEYS[3])
	return 1
end
return 0`

	// 投递前只读检查：旧码已过期、被消费或被重发覆盖时，跳过邮件。
	currentEmailCodeScript = `
if redis.call('get', KEYS[1]) == ARGV[1] and redis.call('get', KEYS[2]) == ARGV[2] and redis.call('pttl', KEYS[1]) > 0 and redis.call('pttl', KEYS[2]) > 0 then
    return 1
end
return 0`

	// 入队失败回滚：仅当值和代次均为本次写入的码时才删除，避免误删重发覆盖的新码。
	deleteEmailCodeIfMatchScript = `
if redis.call('get', KEYS[1]) == ARGV[1] and redis.call('get', KEYS[2]) == ARGV[2] then
	redis.call('del', KEYS[1], KEYS[2])
	return 1
end
return 0`

	// Legacy restore marker: only cleared for compatibility with the previous version.
	legacyUsedCodeKeyPrefix = "used:"
	// 保持原短码 key/value 格式；独立代次 key 与短码同时过期。
	generationCodeKeyPrefix = "emailgen:"

	reserveSendCodeQuotaScript = `
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
local token = ARGV[4]
if redis.call('zscore', KEYS[1], token) then
	return 1
end
redis.call('zremrangebyscore', KEYS[1], '-inf', now - window)
local current = redis.call('zcard', KEYS[1])
if current >= limit then
	return 0
end
redis.call('zadd', KEYS[1], now, token)
redis.call('pexpire', KEYS[1], window)
return 1`
)

func emailCodeTTL() int {
	return EmailCodeExpired * 60
}

func legacyUsedCodeKey(prefix string, key string) string {
	return legacyUsedCodeKeyPrefix + prefix + key
}

func generationCodeKey(prefix string, key string) string {
	return generationCodeKeyPrefix + prefix + key
}

var quotaNow = time.Now

// SetEmailCode writes the short code and an independent random generation in one
// script. The generation remains server-side and identifies this exact issuance,
// even when two consecutive requests generate the same short code.
func SetEmailCode(prefix, key, value string) (string, error) {
	generation, err := newRandomToken()
	if err != nil {
		return "", err
	}
	_, err = emailRedisClient.Eval(setEmailCodeScript,
		[]string{prefix + key, generationCodeKey(prefix, key), legacyUsedCodeKey(prefix, key)}, value, emailCodeTTL(), generation)
	return generation, err
}

// IsEmailCodeCurrent checks the exact queued issuance without consuming or
// extending the short code's TTL. Missing generation metadata is not a match.
func IsEmailCodeCurrent(ctx context.Context, prefix, key, value, generation string) (bool, error) {
	if value == "" || generation == "" {
		return false, nil
	}
	if emailRedisClient == nil {
		return false, errors.New("email code redis not initialized")
	}
	matched, err := emailRedisClient.EvalCtx(ctx, currentEmailCodeScript, []string{prefix + key, generationCodeKey(prefix, key)}, value, generation)
	if err != nil {
		return false, err
	}
	result, ok := matched.(int64)
	if !ok {
		return false, fmt.Errorf("unexpected email code check result type %T", matched)
	}
	return result == 1, nil
}

// DelEmailCodeIfMatch removes only this issuance, including when the newer code
// happens to have the same short value.
func DelEmailCodeIfMatch(prefix, key, value, generation string) error {
	if generation == "" {
		return nil
	}
	_, err := emailRedisClient.Eval(deleteEmailCodeIfMatchScript, []string{prefix + key, generationCodeKey(prefix, key)}, value, generation)
	return err
}

// ConsumeEmailCode permanently consumes a matching, unexpired code. Redis
// errors are distinct from an invalid code; a lost response may mean it was
// already consumed, so callers must never restore it or continue business work.
func ConsumeEmailCode(prefix, key, value string) (bool, error) {
	if value == "" {
		return false, nil
	}
	if emailRedisClient == nil {
		return false, errors.New("email code redis not initialized")
	}
	matched, err := emailRedisClient.Eval(consumeEmailCodeScript,
		[]string{prefix + key, generationCodeKey(prefix, key), legacyUsedCodeKey(prefix, key)}, value)
	if err != nil {
		return false, err
	}
	result, ok := matched.(int64)
	if !ok {
		return false, fmt.Errorf("unexpected email code consumption result type %T", matched)
	}
	return result == 1, nil
}

// TakeSendCodeQuota counts an admitted send attempt in the existing rolling
// window. A failed write or enqueue does not refund it. A unique internal
// member keeps retries of the same Redis command idempotent.
func TakeSendCodeQuota(ctx context.Context, email string) (bool, error) {
	if emailRedisClient == nil {
		return false, errors.New("send code quota redis not initialized")
	}
	token, err := newRandomToken()
	if err != nil {
		return false, err
	}
	reserved, err := emailRedisClient.EvalCtx(ctx, reserveSendCodeQuotaScript,
		[]string{SendCodeQuotaPrefix + email},
		quotaNow().UnixMilli(), SendCodeQuotaPeriod*1000, SendCodeQuota, token)
	if err != nil {
		return false, err
	}
	result, ok := reserved.(int64)
	if !ok {
		return false, fmt.Errorf("unexpected send code quota result type %T", reserved)
	}
	return result == 1, nil
}

func newRandomToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
