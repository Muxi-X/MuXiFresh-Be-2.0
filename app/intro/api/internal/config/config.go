package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	"MuXiFresh-Be-2.0/common/infra"

	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	rest.RestConf
	Infra     infra.Config
	IntroConf zrpc.RpcClientConf
}

func (c *Config) ApplyInfra() {
	c.Infra.ApplyMiddlewares(&c.RestConf)
	c.Infra.ApplyEtcd(&c.IntroConf.Etcd)
}

// ValidateStartup checks the effective service configuration after ApplyInfra.
func (c *Config) ValidateStartup(v *configvalidate.Validator) {
	v.REST(c.RestConf)
	v.RPCClient("IntroConf", c.IntroConf)
	v.RpcAuth(c.Infra.RpcAuth)
}
