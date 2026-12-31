package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	"MuXiFresh-Be-2.0/common/infra"

	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	rest.RestConf
	Infra   infra.Config
	JwtAuth struct {
		AccessSecret string
		AccessExpire int64
	}
	AssignmentConf zrpc.RpcClientConf
	SubmissionConf zrpc.RpcClientConf
	CommentConf    zrpc.RpcClientConf
	UserConf       zrpc.RpcClientConf
}

func (c *Config) ApplyInfra() {
	c.Infra.ApplyMiddlewares(&c.RestConf)
	c.Infra.ApplyEtcd(
		&c.AssignmentConf.Etcd,
		&c.SubmissionConf.Etcd,
		&c.CommentConf.Etcd,
		&c.UserConf.Etcd,
	)
}

// ValidateStartup checks the effective service configuration after ApplyInfra.
func (c *Config) ValidateStartup(v *configvalidate.Validator) {
	v.REST(c.RestConf)
	v.JWT("JwtAuth.AccessSecret", c.JwtAuth.AccessSecret)
	v.RPCClient("AssignmentConf", c.AssignmentConf)
	v.RPCClient("SubmissionConf", c.SubmissionConf)
	v.RPCClient("CommentConf", c.CommentConf)
	v.RPCClient("UserConf", c.UserConf)
	v.RpcAuth(c.Infra.RpcAuth)
}
