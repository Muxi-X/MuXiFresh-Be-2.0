package infra

import (
	"reflect"
	"testing"

	"github.com/zeromicro/go-zero/core/discov"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

func TestApplyEtcdKeepsServiceKey(t *testing.T) {
	c := Config{Etcd: EtcdConf{
		Hosts: []string{"etcd:2379"},
		User:  "user",
		Pass:  "pass",
	}}
	target := discov.EtcdConf{Key: "user.rpc"}

	c.ApplyEtcd(&target)

	if target.Key != "user.rpc" {
		t.Fatalf("service key changed to %q", target.Key)
	}
	if !reflect.DeepEqual(target.Hosts, c.Etcd.Hosts) {
		t.Fatalf("unexpected Etcd hosts: %v", target.Hosts)
	}
	if target.User != "user" || target.Pass != "pass" {
		t.Fatalf("Etcd credentials were not applied")
	}
}

func TestApplyEtcdOverwritesConnectionButNotServiceIdentity(t *testing.T) {
	c := Config{Etcd: EtcdConf{
		Hosts:              []string{"shared-etcd.invalid:2379"},
		User:               "fixture-user",
		Pass:               "fixture-not-a-password",
		CertFile:           "fixture-cert.pem",
		CertKeyFile:        "fixture-key.pem",
		CACertFile:         "fixture-ca.pem",
		InsecureSkipVerify: true,
	}}
	first := discov.EtcdConf{Key: "first.rpc", Hosts: []string{"old.invalid:2379"}}
	second := discov.EtcdConf{Key: "second.rpc"}
	c.ApplyEtcd(&first, nil, &second)

	for _, target := range []*discov.EtcdConf{&first, &second} {
		if !reflect.DeepEqual(target.Hosts, c.Etcd.Hosts) ||
			target.User != c.Etcd.User || target.Pass != c.Etcd.Pass ||
			target.CertFile != c.Etcd.CertFile || target.CertKeyFile != c.Etcd.CertKeyFile ||
			target.CACertFile != c.Etcd.CACertFile || !target.InsecureSkipVerify {
			t.Fatal("shared Etcd connection was not copied")
		}
	}
	if first.Key != "first.rpc" || second.Key != "second.rpc" {
		t.Fatal("service-owned Etcd keys changed")
	}
	first.Hosts[0] = "mutated.invalid:2379"
	if second.Hosts[0] != "shared-etcd.invalid:2379" || c.Etcd.Hosts[0] != "shared-etcd.invalid:2379" {
		t.Fatal("Etcd targets alias shared host slice")
	}

	// A missing connection field is not a fallback to the per-service
	// value. ApplyEtcd copies even empty/false values, unlike middlewares.
	Config{}.ApplyEtcd(&first)
	if first.Key != "first.rpc" || len(first.Hosts) != 0 || first.User != "" || first.Pass != "" ||
		first.CertFile != "" || first.CertKeyFile != "" || first.CACertFile != "" || first.InsecureSkipVerify {
		t.Fatal("empty infra Etcd fields did not overwrite previous connection")
	}
}

func TestApplyMiddlewaresEnablesMatchingServerFieldsOnly(t *testing.T) {
	var httpConf rest.RestConf
	var rpcConf zrpc.RpcServerConf

	// Infra false is not an override. Service Trace remains true.
	httpConf.Middlewares.Trace = true
	rpcConf.Middlewares.Trace = true

	c := Config{Middlewares: MiddlewaresConf{
		Recover: true, Timeout: true, MaxBytes: true, Gunzip: true,
		Stat: true, Duration: true,
	}}
	c.ApplyMiddlewares(&httpConf, &rpcConf)
	if !httpConf.Middlewares.Trace || !httpConf.Middlewares.Recover ||
		!httpConf.Middlewares.Timeout || !httpConf.Middlewares.MaxBytes ||
		!httpConf.Middlewares.Gunzip || httpConf.Middlewares.Log {
		t.Fatal("unexpected REST middleware merge")
	}
	if !rpcConf.Middlewares.Trace || !rpcConf.Middlewares.Recover ||
		!rpcConf.Middlewares.Stat || rpcConf.Middlewares.Breaker {
		t.Fatal("unexpected RPC server middleware merge")
	}
}
