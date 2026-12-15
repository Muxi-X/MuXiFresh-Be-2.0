package code

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"github.com/jinzhu/copier"
	"github.com/zeromicro/go-zero/core/limit"
)

// EmailCodeExpired 邮箱验证码过期时间
var EmailCodeExpired int

// Conf captcha 配置
type Conf struct {
	Height          int
	Width           int
	Length          int
	Maxskew         float64
	Dotcount        int
	ExpireTime      int
	DebugExpireTime int
	TestingKey      string
}

var conf Conf

// 实际发码配额按邮箱统计，仅在所有参数/图形验证码校验通过后扣减。
// 共享出口用户的失败尝试只消耗 middleware 的 IP 请求保护，不会挤占正常发码额度。
const (
	SendCodeQuotaPeriod = 600
	SendCodeQuota       = 5
	SendCodeQuotaPrefix = "sendquota:userauth:email:"
)

var sendCodeQuotaLimiter *limit.PeriodLimit

func Load(c config.Config, ctx *svc.ServiceContext) {
	copier.Copy(&conf, c.CaptchaConf)
	redisClient = ctx.RedisClient
	sendCodeQuotaLimiter = limit.NewPeriodLimit(SendCodeQuotaPeriod, SendCodeQuota, redisClient, SendCodeQuotaPrefix)
	EmailCodeExpired = c.EmailCodeExpired
	if EmailCodeExpired <= 0 {
		// 缺失时验证码会永不过期（或不合法），必须 fail fast。
		panic("EmailCodeExpired must be positive")
	}
}
