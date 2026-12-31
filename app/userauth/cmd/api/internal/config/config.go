package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	"MuXiFresh-Be-2.0/common/infra"
	"math"

	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

type CaptchaConf struct {
	Height          int
	Width           int
	Length          int
	Maxskew         float64
	Dotcount        int
	ExpireTime      int
	DebugExpireTime int
	TestingKey      string
}

type Config struct {
	rest.RestConf
	Infra             infra.Config
	AccountCenterConf zrpc.RpcClientConf
	JwtAuth           struct {
		AccessSecret string
		AccessExpire int64
	}
	CaptchaConf      *CaptchaConf
	EmailCodeExpired int
	// EnforceSendCodeCaptcha 控制发码接口是否强制校验图形验证码。默认 false 兼容
	// 尚未适配的前端；前端 #51 上线后在 Nacos 置 true 开启强制校验。
	EnforceSendCodeCaptcha bool
	// TrustedProxyCIDRs 是限速中间件解析 X-Forwarded-For 时信任的代理网段，
	// 必须在 user-auth 服务配置中显式填写实际 Caddy/gateway 网段，缺失会启动失败。
	TrustedProxyCIDRs []string
	JwtAuthChPass     struct {
		AccessSecret string
		AccessExpire int64
	}
}

func (c *Config) ApplyInfra() {
	c.Infra.ApplyMiddlewares(&c.RestConf)
	c.Infra.ApplyEtcd(&c.AccountCenterConf.Etcd)
}

// ValidateStartup checks the mandatory auth dependencies before constructing
// servers, RPC clients, rate limiters or email workers.
func (c *Config) ValidateStartup(v *configvalidate.Validator) {
	v.REST(c.RestConf)
	v.RPCClient("AccountCenterConf", c.AccountCenterConf)
	v.JWT("JwtAuth.AccessSecret", c.JwtAuth.AccessSecret)
	v.Positive("JwtAuth.AccessExpire", c.JwtAuth.AccessExpire)
	v.JWT("JwtAuthChPass.AccessSecret", c.JwtAuthChPass.AccessSecret)
	v.Positive("JwtAuthChPass.AccessExpire", c.JwtAuthChPass.AccessExpire)
	v.Positive("EmailCodeExpired", int64(c.EmailCodeExpired))
	if _, err := ParseTrustedProxyCIDRs(c.TrustedProxyCIDRs); err != nil {
		v.ServiceField("TrustedProxyCIDRs", "must contain at least one valid IP address or CIDR network")
	}
	// Captcha endpoints exist even when the send-code compatibility switch is
	// off, so these dimensions and expiration remain necessary.
	if c.CaptchaConf == nil {
		v.ServiceField("CaptchaConf", "required")
	} else {
		v.Positive("CaptchaConf.Height", int64(c.CaptchaConf.Height))
		v.Positive("CaptchaConf.Width", int64(c.CaptchaConf.Width))
		v.Positive("CaptchaConf.Length", int64(c.CaptchaConf.Length))
		v.Positive("CaptchaConf.ExpireTime", int64(c.CaptchaConf.ExpireTime))
		if c.CaptchaConf.Dotcount < 0 {
			v.ServiceField("CaptchaConf.Dotcount", "must be nonnegative")
		}
		if c.CaptchaConf.Maxskew < 0 || math.IsNaN(c.CaptchaConf.Maxskew) || math.IsInf(c.CaptchaConf.Maxskew, 0) {
			v.ServiceField("CaptchaConf.Maxskew", "must be finite and nonnegative")
		}
	}
	v.RpcAuth(c.Infra.RpcAuth)
	v.Redis(c.Infra.Redis)
	v.SMTP(c.Infra.SMTP)
	v.ObjectStorage(c.Infra.ObjectStorage)
}
