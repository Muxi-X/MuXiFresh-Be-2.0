package code

import (
	"crypto/subtle"
	"errors"
	"strings"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

// consumeCaptchaScript 仅当答案匹配时删除验证码 key，保证校验与消费原子化。
const consumeCaptchaScript = `
if redis.call('get', KEYS[1]) == ARGV[1] then
	redis.call('del', KEYS[1])
	return 1
end
return 0`

// RedisStore 实现 base64Captcha.Store interface
type RedisStore struct {
	RedisClient *redis.Redis
	KeyPrefix   string
}

var redisClient *redis.Redis

// Set 实现 base64Captcha.Store interface 的 Set ⽅法
func (s *RedisStore) Set(key string, value string) error {
	ExpireTime := 60 * conf.ExpireTime
	if err := s.RedisClient.Setex(s.KeyPrefix+key, value, ExpireTime); err != nil {
		return errors.New("⽆法存储图⽚验证码答案")
	}
	return nil
}

// Get 实现 base64Captcha.Store interface 的 Get ⽅法
func (s *RedisStore) Get(key string, clear bool) string {
	key = s.KeyPrefix + key
	val, err := s.RedisClient.Get(key)
	if err != nil {
		return ""
	}
	if clear {
		s.RedisClient.Del(key)
	}
	return val
}

// Verify 实现 base64Captcha.Store interface 的 Verify ⽅法。
// clear=true 时用 Lua 原子地"匹配则消费"，避免并发复用与两步操作竞态。
func (s *RedisStore) Verify(key, answer string, clear bool) bool {
	matched, _ := s.verifyWithError(key, answer, clear)
	return matched
}

// verifyWithError 区分不匹配与 Redis 访问错误，供需要准确错误分类的业务调用。
func (s *RedisStore) verifyWithError(key, answer string, clear bool) (bool, error) {
	answer = strings.TrimSpace(answer)
	if key == "" || answer == "" {
		return false, nil
	}
	if clear {
		matched, err := s.RedisClient.Eval(consumeCaptchaScript, []string{s.KeyPrefix + key}, answer)
		if err != nil {
			return false, err
		}
		result, ok := matched.(int64)
		return ok && result == 1, nil
	}
	v := strings.TrimSpace(s.Get(key, false))
	return subtle.ConstantTimeCompare([]byte(v), []byte(answer)) == 1, nil
}
