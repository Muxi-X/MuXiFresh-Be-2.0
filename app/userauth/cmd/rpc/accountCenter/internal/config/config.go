package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	"MuXiFresh-Be-2.0/common/infra"

	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	zrpc.RpcServerConf
	Infra           infra.Config
	DefaultUserInfo struct {
		Avatar   string
		NickName string
	}
}

func (c *Config) ApplyInfra() {
	c.Infra.ApplyMiddlewares(&c.RpcServerConf)
	c.Infra.ApplyEtcd(&c.RpcServerConf.Etcd)
}

// ValidateStartup checks the effective service configuration after ApplyInfra.
func (c *Config) ValidateStartup(v *configvalidate.Validator) {
	v.RPCServer(c.RpcServerConf)
	v.RpcAuth(c.Infra.RpcAuth)
	v.MongoDB(c.Infra.MongoDB)
}
