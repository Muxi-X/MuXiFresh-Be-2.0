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
	// TrustedProxyCIDRs 是限速中间件解析 X-Forwarded-For 时信任的代理网段，
	// 留空时回退到内网段兼容模式；生产建议显式配置为实际 Caddy/gateway 网段。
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
