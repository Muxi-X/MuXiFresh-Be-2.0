// Package testfixture holds synthetic input for configuration package tests.
// Production configuration loading never imports this package.
package testfixture

import (
	"errors"
	"testing"

	"MuXiFresh-Be-2.0/common/configvalidate"
	"MuXiFresh-Be-2.0/common/infra"
	"github.com/zeromicro/go-zero/core/discov"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

const Secret = "fixture-not-a-deployment-secret"

func REST() rest.RestConf {
	return rest.RestConf{ServiceConf: service.ServiceConf{Name: "fixture"}, Port: 18080}
}

func RPCServer() zrpc.RpcServerConf {
	return zrpc.RpcServerConf{ServiceConf: service.ServiceConf{Name: "fixture"}, ListenOn: ":18090", Etcd: discov.EtcdConf{Key: "fixture.rpc"}}
}

func RPCClient() zrpc.RpcClientConf {
	return zrpc.RpcClientConf{Etcd: discov.EtcdConf{Key: "fixture.rpc"}}
}

func Infra() infra.Config {
	return infra.Config{
		Etcd:          infra.EtcdConf{Hosts: []string{"fixture-etcd.invalid:2379"}},
		RpcAuth:       infra.RpcAuthConf{Token: Secret},
		MongoDB:       infra.MongoDBConf{URL: "mongodb://fixture-mongo.invalid:27017", DB: "fixture_db"},
		Redis:         redis.RedisConf{Host: "fixture-redis.invalid:6379", Type: "node"},
		SMTP:          infra.SMTPConf{Host: "fixture-mail.invalid", Port: "465", UserName: "fixture@example.invalid", Password: Secret},
		ObjectStorage: infra.ObjectStorageConf{AccessKey: Secret, SecretKey: Secret, BucketName: "fixture", DomainName: "https://fixture.invalid"},
	}
}

type StartupConfig interface {
	ApplyInfra()
	ValidateStartup(*configvalidate.Validator)
}

func Check(serviceID string, c StartupConfig) error {
	c.ApplyInfra()
	v := configvalidate.New(serviceID, "shared-test")
	c.ValidateStartup(v)
	return v.Err()
}

func ExpectFields(t *testing.T, err error, want ...configvalidate.Problem) {
	t.Helper()
	var actual *configvalidate.Error
	if !errors.As(err, &actual) {
		t.Fatalf("expected startup validation error, got %v", err)
	}
	if len(actual.Problems) != len(want) {
		t.Fatalf("unexpected number of diagnostics: %v", err)
	}
	for _, p := range want {
		found := false
		for _, a := range actual.Problems {
			if a.DataID == p.DataID && a.Field == p.Field {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing data ID %q field %s: %v", p.DataID, p.Field, err)
		}
	}
}
