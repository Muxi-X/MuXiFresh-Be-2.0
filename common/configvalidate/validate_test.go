package configvalidate_test

import (
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/common/configvalidate"
	fixture "MuXiFresh-Be-2.0/common/configvalidate/testfixture"
	"MuXiFresh-Be-2.0/common/infra"
	"github.com/zeromicro/go-zero/core/discov"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/zrpc"
)

func TestRPCClientTargetPrecedenceAndSharedEtcd(t *testing.T) {
	for _, c := range []zrpc.RpcClientConf{
		{Endpoints: []string{"fixture.invalid:18090"}, Target: " ", Etcd: discov.EtcdConf{User: "unpaired"}},
		{Target: "dns:///fixture.invalid:18090", Etcd: discov.EtcdConf{User: "unpaired"}},
		{Etcd: discov.EtcdConf{Hosts: []string{"fixture.invalid:2379"}, Key: "fixture.rpc"}},
	} {
		v := configvalidate.New("api", "shared-test")
		v.RPCClient("UserConf", c)
		if err := v.Err(); err != nil {
			t.Fatal(err)
		}
	}
	v := configvalidate.New("api", "shared-test")
	v.RPCClient("UserConf", zrpc.RpcClientConf{Endpoints: []string{""}, Target: "dns:///fixture.invalid:18090"})
	fixture.ExpectFields(t, v.Err(), configvalidate.Problem{DataID: "api", Field: "UserConf.Endpoints[0]"})
	v = configvalidate.New("api", "shared-test")
	v.RPCClient("AssignmentConf", zrpc.RpcClientConf{})
	v.RPCClient("UserConf", zrpc.RpcClientConf{})
	fixture.ExpectFields(t, v.Err(), configvalidate.Problem{DataID: "api", Field: "AssignmentConf.Etcd.Key"}, configvalidate.Problem{DataID: "api", Field: "UserConf.Etcd.Key"}, configvalidate.Problem{DataID: "shared-test", Field: "Etcd.Hosts"})
}

func TestConditionalEtcdAndRPCAuthConfig(t *testing.T) {
	c := fixture.RPCServer()
	c.Etcd.Hosts = []string{""}
	c.Etcd.User = "fixture-account"
	c.Etcd.CertFile = "fixture-cert"
	c.Auth = true
	v := configvalidate.New("rpc", "shared-test")
	v.RPCServer(c)
	fixture.ExpectFields(t, v.Err(),
		configvalidate.Problem{DataID: "shared-test", Field: "Etcd.Hosts[0]"}, configvalidate.Problem{DataID: "shared-test", Field: "Etcd.Pass"},
		configvalidate.Problem{DataID: "shared-test", Field: "Etcd.CertKeyFile"}, configvalidate.Problem{DataID: "shared-test", Field: "Etcd.CACertFile"},
		configvalidate.Problem{DataID: "rpc", Field: "Redis.Host"}, configvalidate.Problem{DataID: "rpc", Field: "Redis.Type"}, configvalidate.Problem{DataID: "rpc", Field: "Redis.Key"})
	c.Etcd = discov.EtcdConf{}
	c.Redis = redis.RedisKeyConf{RedisConf: redis.RedisConf{Host: "fixture.invalid:6379", Type: "node"}, Key: "fixture"}
	v = configvalidate.New("rpc", "shared-test")
	v.RPCServer(c)
	if err := v.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestValidationErrorsContainNoValues(t *testing.T) {
	const sentinel = "SYNTHETIC-SENSITIVE-SENTINEL"
	v := configvalidate.New("auth", "shared-test")
	v.MongoDB(infra.MongoDBConf{URL: "mongodb://" + sentinel + "%zz", DB: "fixture"})
	v.SMTP(infra.SMTPConf{Host: "fixture.invalid", Port: "70000", UserName: sentinel, Password: ""})
	v.Redis(redis.RedisConf{Host: "fixture.invalid:6379", Type: sentinel})
	c := fixture.REST()
	c.Port = 0
	c.CertFile = sentinel
	v.REST(c)
	err := v.Err()
	if err == nil || strings.Contains(err.Error(), sentinel) || !strings.Contains(err.Error(), `service "auth"`) || !strings.Contains(err.Error(), `data ID "shared-test"`) {
		t.Fatal("invalid config diagnostics not redacted")
	}
	fixture.ExpectFields(t, err,
		configvalidate.Problem{DataID: "shared-test", Field: "MongoDB.URL"}, configvalidate.Problem{DataID: "shared-test", Field: "SMTP.Port"},
		configvalidate.Problem{DataID: "shared-test", Field: "SMTP.UserName"}, configvalidate.Problem{DataID: "shared-test", Field: "SMTP.Password"}, configvalidate.Problem{DataID: "shared-test", Field: "Redis.Type"},
		configvalidate.Problem{DataID: "auth", Field: "Port"}, configvalidate.Problem{DataID: "auth", Field: "KeyFile"},
	)
}

func TestMongoDBURIValidationDoesNotRequireReachableHost(t *testing.T) {
	for _, uri := range []string{"mongodb://example.invalid:27017", "mongodb://fixture-user:fixture-secret@first.invalid:27017,second.invalid:27017/?replicaSet=rs0", "mongodb+srv://fixture-user:fixture-secret@unreachable.invalid"} {
		v := configvalidate.New("rpc", "shared-test")
		v.MongoDB(infra.MongoDBConf{URL: uri, DB: "fixture_db"})
		if err := v.Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSMTPPortUsesRuntimeServiceResolution(t *testing.T) {
	c := fixture.Infra().SMTP
	for _, port := range []string{"465", "smtp"} {
		c.Port = port
		v := configvalidate.New("user-auth", "shared-test")
		v.SMTP(c)
		if err := v.Err(); err != nil {
			t.Fatal(err)
		}
	}
	c.Port = "fixture-not-a-real-tcp-service"
	v := configvalidate.New("user-auth", "shared-test")
	v.SMTP(c)
	fixture.ExpectFields(t, v.Err(), configvalidate.Problem{DataID: "shared-test", Field: "SMTP.Port"})
}

func TestRPCListenOnHostAndPortSyntax(t *testing.T) {
	for _, addr := range []string{":18090", "localhost:18090", "backend_internal.lan.:18090", "127.0.0.1:18090", "[::1]:18090", "[fe80::1%eth0]:18090"} {
		c := fixture.RPCServer()
		c.ListenOn = addr
		c.Etcd = discov.EtcdConf{}
		v := configvalidate.New("rpc", "shared-test")
		v.RPCServer(c)
		if err := v.Err(); err != nil {
			t.Fatalf("valid fixture rejected: %s: %v", addr, err)
		}
	}
	for _, addr := range []string{"bad host:18090", "host/name:18090", "127.0.0.1:+18090", "[backend:8080]:18090", "127.0.0.1:0", "127.0.0.1:65536"} {
		c := fixture.RPCServer()
		c.ListenOn = addr
		c.Etcd = discov.EtcdConf{}
		v := configvalidate.New("rpc", "shared-test")
		v.RPCServer(c)
		fixture.ExpectFields(t, v.Err(), configvalidate.Problem{DataID: "rpc", Field: "ListenOn"})
	}
}
