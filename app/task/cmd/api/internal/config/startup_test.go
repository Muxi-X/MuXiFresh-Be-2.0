package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	fixture "MuXiFresh-Be-2.0/common/configvalidate/testfixture"
	"MuXiFresh-Be-2.0/common/infra"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"testing"
)

func TestStartupValidation(t *testing.T) {
	const id = "task"
	makeConfig := func() Config {
		c := Config{RestConf: fixture.REST(), Infra: fixture.Infra(), AssignmentConf: fixture.RPCClient(), SubmissionConf: fixture.RPCClient(), CommentConf: fixture.RPCClient(), UserConf: fixture.RPCClient()}
		// No mail, Redis or object storage dependency for this API.
		c.Infra.Redis = redis.RedisConf{}
		c.Infra.SMTP = infra.SMTPConf{}
		c.Infra.ObjectStorage = infra.ObjectStorageConf{}
		c.Infra.MongoDB = infra.MongoDBConf{}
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
	direct.AssignmentConf.Etcd.Key = ""
	direct.AssignmentConf.Endpoints = []string{"fixture-direct.invalid:19000"}
	direct.SubmissionConf.Etcd.Key = ""
	direct.SubmissionConf.Endpoints = []string{"fixture-direct.invalid:19000"}
	direct.CommentConf.Etcd.Key = ""
	direct.CommentConf.Endpoints = []string{"fixture-direct.invalid:19000"}
	direct.UserConf.Etcd.Key = ""
	direct.UserConf.Endpoints = []string{"fixture-direct.invalid:19000"}
	if err := fixture.Check(id, &direct); err != nil {
		t.Fatal(err)
	}
	c = makeConfig()
	c.Infra.RpcAuth.Token = ""
	c.AssignmentConf.Etcd.Key = ""
	c.SubmissionConf.Etcd.Key = ""
	c.CommentConf.Etcd.Key = ""
	c.UserConf.Etcd.Key = ""
	c.JwtAuth.AccessSecret = ""
	fixture.ExpectFields(t, fixture.Check(id, &c),
		configvalidate.Problem{DataID: "shared-test", Field: "RpcAuth.Token"},
		configvalidate.Problem{DataID: id, Field: "AssignmentConf.Etcd.Key"},
		configvalidate.Problem{DataID: id, Field: "SubmissionConf.Etcd.Key"},
		configvalidate.Problem{DataID: id, Field: "CommentConf.Etcd.Key"},
		configvalidate.Problem{DataID: id, Field: "UserConf.Etcd.Key"},
		configvalidate.Problem{DataID: id, Field: "JwtAuth.AccessSecret"},
	)
}
