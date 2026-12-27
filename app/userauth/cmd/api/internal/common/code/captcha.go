// Package captcha 处理图⽚验证码逻辑
package code

import (
	"github.com/mojocn/base64Captcha"
)

type Captcha struct {
	Base64Captcha *base64Captcha.Captcha
}

// NewCaptcha 每次按当前 redisClient 构造验证码实例，避免跨测试/重载配置时
// 单例仍持有旧的 Redis store。
func NewCaptcha() *Captcha {
	store := RedisStore{
		RedisClient: redisClient,
		KeyPrefix:   "fresh" + ":captcha:",
	}
	driver := base64Captcha.NewDriverDigit(
		conf.Height,
		conf.Width,
		conf.Length,   // ⻓度
		conf.Maxskew,  // 数字的最⼤倾斜⻆度
		conf.Dotcount, // 图⽚背景⾥的混淆点数量
	)
	return &Captcha{
		Base64Captcha: base64Captcha.NewCaptcha(driver, &store),
	}
}

// GenerateCaptcha ⽣成图⽚验证码
func (c *Captcha) GenerateCaptcha() (id string, b64s string, err error) {
	return c.Base64Captcha.Generate()
}

// VerifyCaptcha 验证验证码是否正确，验证通过即消费（一次性）。
func (c *Captcha) VerifyCaptcha(id string, answer string) (match bool) {
	matched, _ := c.VerifyCaptchaWithError(id, answer)
	return matched
}

// VerifyCaptchaWithError 验证验证码并消费，同时把存储访问错误向上返回，
// 避免 Redis 故障被误判成用户输入错误。
func (c *Captcha) VerifyCaptchaWithError(id string, answer string) (bool, error) {
	switch store := c.Base64Captcha.Store.(type) {
	case *RedisStore:
		return store.verifyWithError(id, answer, true)
	default:
		return c.Base64Captcha.Store.Verify(id, answer, true), nil
	}
}
