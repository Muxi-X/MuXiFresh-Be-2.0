package infra

import (
	"reflect"
	"testing"

	"github.com/zeromicro/go-zero/core/discov"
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
