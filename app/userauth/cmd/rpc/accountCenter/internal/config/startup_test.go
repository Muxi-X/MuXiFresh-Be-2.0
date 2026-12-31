package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	fixture "MuXiFresh-Be-2.0/common/configvalidate/testfixture"
	"MuXiFresh-Be-2.0/common/infra"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"testing"
)

func TestStartupValidation(t *testing.T) {
	const id = "accountCenter"
	makeConfig := func() Config {
		c := Config{RpcServerConf: fixture.RPCServer(), Infra: fixture.Infra()}
		c.Infra.Redis = redis.RedisConf{}
		c.Infra.SMTP = infra.SMTPConf{}
		c.Infra.ObjectStorage = infra.ObjectStorageConf{}
		return c
	}
	c := makeConfig()
	// Health=false, Timeout=0, CpuThreshold=0 and any legacy business defaults
	// remain untouched and valid while the required dependencies are present.
	if err := fixture.Check(id, &c); err != nil {
		t.Fatal(err)
	}
	direct := makeConfig()
	direct.Infra.Etcd = infra.EtcdConf{}
	direct.Etcd.Key = ""
	if err := fixture.Check(id, &direct); err != nil {
		t.Fatal(err)
	}
	c = makeConfig()
	c.Infra.MongoDB.URL = ""
	c.Infra.RpcAuth.Token = ""
	c.Etcd.Key = ""
	fixture.ExpectFields(t, fixture.Check(id, &c),
		configvalidate.Problem{DataID: id, Field: "Etcd.Key"},
		configvalidate.Problem{DataID: "shared-test", Field: "MongoDB.URL"},
		configvalidate.Problem{DataID: "shared-test", Field: "RpcAuth.Token"},
	)
}
