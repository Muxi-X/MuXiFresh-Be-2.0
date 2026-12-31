package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	fixture "MuXiFresh-Be-2.0/common/configvalidate/testfixture"
	"MuXiFresh-Be-2.0/common/infra"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"testing"
)

func TestStartupValidation(t *testing.T) {
	const id = "schedule-api"
	makeConfig := func() Config {
		c := Config{RestConf: fixture.REST(), Infra: fixture.Infra(), ScheduleConf: fixture.RPCClient()}
		// No mail, Redis or object storage dependency for this API.
		c.Infra.Redis = redis.RedisConf{}
		c.Infra.SMTP = infra.SMTPConf{}
		c.Infra.ObjectStorage = infra.ObjectStorageConf{}
		c.JwtAuth.AccessSecret = fixture.Secret // AccessExpire remains legally zero here.
		return c
	}
	c := makeConfig()
	if err := fixture.Check(id, &c); err != nil {
		t.Fatal(err)
	}
	// Client must preserve direct Endpoints mode even without Etcd hosts/keys.
	direct := makeConfig()
	direct.Infra.Etcd = infra.EtcdConf{}
	direct.ScheduleConf.Etcd.Key = ""
	direct.ScheduleConf.Endpoints = []string{"fixture-direct.invalid:19000"}
	if err := fixture.Check(id, &direct); err != nil {
		t.Fatal(err)
	}
	c = makeConfig()
	c.Infra.RpcAuth.Token = ""
	c.ScheduleConf.Etcd.Key = ""
	c.JwtAuth.AccessSecret = ""
	c.Infra.MongoDB.DB = ""
	fixture.ExpectFields(t, fixture.Check(id, &c),
		configvalidate.Problem{DataID: "shared-test", Field: "RpcAuth.Token"},
		configvalidate.Problem{DataID: id, Field: "ScheduleConf.Etcd.Key"},
		configvalidate.Problem{DataID: id, Field: "JwtAuth.AccessSecret"},
		configvalidate.Problem{DataID: "shared-test", Field: "MongoDB.DB"},
	)
}
