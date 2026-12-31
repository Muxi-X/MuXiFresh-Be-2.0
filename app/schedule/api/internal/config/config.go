package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	"MuXiFresh-Be-2.0/common/infra"

	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	rest.RestConf
	Infra        infra.Config
	ScheduleConf zrpc.RpcClientConf
	JwtAuth      struct {
		AccessSecret string
		AccessExpire int64
	}
}

func (c *Config) ApplyInfra() {
	c.Infra.ApplyMiddlewares(&c.RestConf)
	c.Infra.ApplyEtcd(&c.ScheduleConf.Etcd)
}

// ValidateStartup checks the effective service configuration after ApplyInfra.
func (c *Config) ValidateStartup(v *configvalidate.Validator) {
	v.REST(c.RestConf)
	v.JWT("JwtAuth.AccessSecret", c.JwtAuth.AccessSecret)
	v.RPCClient("ScheduleConf", c.ScheduleConf)
	v.RpcAuth(c.Infra.RpcAuth)
	v.MongoDB(c.Infra.MongoDB)
}
