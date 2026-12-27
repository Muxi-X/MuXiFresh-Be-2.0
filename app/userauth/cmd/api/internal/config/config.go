package config

import (
	"MuXiFresh-Be-2.0/common/infra"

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
