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
	// 写入新码时同时清除旧的「已消费标记」：标记绑定最近一次消费回执，
	// 新一代码写入后旧标记必须失效。
	setEmailCodeScript = `
redis.call('setex', KEYS[1], ARGV[2], ARGV[1])
redis.call('setex', KEYS[3], ARGV[2], ARGV[3])
redis.call('del', KEYS[2])
return 1`

	// 校验通过即消费：值相等才删除，并留下「已消费标记」记录该码的剩余有效期
	// （PTTL），供业务失败时按相同的剩余 TTL 恢复。标记的 TTL 即原始截止时间。
	consumeEmailCodeScript = `
if redis.call('get', KEYS[1]) == ARGV[1] then
	local ttl = redis.call('pttl', KEYS[1])
	if ttl <= 0 then
		return 0
	end
	redis.call('del', KEYS[1])
	redis.call('psetex', KEYS[2], ttl, ARGV[2] .. ':' .. ARGV[1])
	return 1
end
return 0`

	// 恢复本次消费掉的码：仅当「已消费标记」仍是本次回执与短码、且当前没有更新的码时才写回，
	// 并把标记剩余的 TTL 原样应用给码，使其不晚于原始截止时间；剩余 TTL 已耗尽则
	// 视为失败，不复活过期码。
	restoreEmailCodeScript = `
if redis.call('get', KEYS[2]) == ARGV[2] .. ':' .. ARGV[1] then
	local ttl = redis.call('pttl', KEYS[2])
	if ttl <= 0 then
		redis.call('del', KEYS[2])
		return 0
	end
	if redis.call('exists', KEYS[1]) == 0 then
		redis.call('psetex', KEYS[1], ttl, ARGV[1])
		redis.call('del', KEYS[2])
		return 1
	end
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

	// 已消费标记的 key 前缀，放在码 key 命名空间之外，避免邮箱中含后缀时撞 key。
	usedCodeKeyPrefix = "used:"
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

	releaseSendCodeQuotaScript = `
return redis.call('zrem', KEYS[1], ARGV[1])`
)

func emailCodeTTL() int {
	return EmailCodeExpired * 60
}

func usedCodeKey(prefix string, key string) string {
	return usedCodeKeyPrefix + prefix + key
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
		[]string{prefix + key, usedCodeKey(prefix, key), generationCodeKey(prefix, key)}, value, emailCodeTTL(), generation)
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

// RestoreEmailCode restores only the exact consumption attempt that failed, not
// a later generation or another consumption of the same short code. The receipt
// is issued server-side by ConsumeEmailCode and is never supplied by a client.
// The original deadline and generation are preserved.
func RestoreEmailCode(prefix, key, value, receipt string) error {
	if receipt == "" {
		return nil
	}
	_, err := emailRedisClient.Eval(restoreEmailCodeScript,
		[]string{prefix + key, usedCodeKey(prefix, key)}, value, receipt)
	return err
}

// ConsumeEmailCode returns a unique receipt on success, or an empty string on
// rejection/error. Legacy active short-code values remain valid across upgrades;
// a new receipt is generated for every consumption, including after restoration.
func ConsumeEmailCode(prefix, key, value string) string {
	if value == "" {
		return ""
	}
	receipt, err := newRandomToken()
	if err != nil {
		return ""
	}
	matched, err := emailRedisClient.Eval(consumeEmailCodeScript,
		[]string{prefix + key, usedCodeKey(prefix, key)}, value, receipt)
	if err != nil {
		return ""
	}
	if result, ok := matched.(int64); ok && result == 1 {
		return receipt
	}
	return ""
}

// TakeSendCodeQuota 原子预占按邮箱统计的实际发码配额；需在校验通过后调用。
// 返回的预占标识用于失败回滚，避免旧窗口的迟到归还误扣新窗口额度。
func TakeSendCodeQuota(ctx context.Context, email string) (bool, string, error) {
	if emailRedisClient == nil {
		return false, "", errors.New("send code quota redis not initialized")
	}
	token, err := newRandomToken()
	if err != nil {
		return false, "", err
	}
	reserved, err := emailRedisClient.EvalCtx(ctx, reserveSendCodeQuotaScript,
		[]string{SendCodeQuotaPrefix + email},
		quotaNow().UnixMilli(), SendCodeQuotaPeriod*1000, SendCodeQuota, token)
	if err != nil {
		// EvalCtx 超时等不确定失败时服务端可能已预占；用独立短上下文按同一 token
		// 尽力回滚，避免丢失 token 造成配额白占。
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = ReleaseSendCodeQuota(cleanupCtx, email, token)
		cancel()
		return false, "", err
	}
	result, ok := reserved.(int64)
	if !ok || result != 1 {
		return false, "", nil
	}
	return true, token, nil
}

// ReleaseSendCodeQuota 按预占标识归还一次已扣减的发码配额；仅用于已扣减但发码
// 失败的回滚路径，重复归还或旧窗口的迟到归还都只会移除已不存在的成员。
func ReleaseSendCodeQuota(ctx context.Context, email string, token string) error {
	if emailRedisClient == nil {
		return errors.New("send code quota redis not initialized")
	}
	if token == "" {
		return errors.New("empty send code quota token")
	}
	_, err := emailRedisClient.EvalCtx(ctx, releaseSendCodeQuotaScript,
		[]string{SendCodeQuotaPrefix + email}, token)
	return err
}

func newRandomToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
