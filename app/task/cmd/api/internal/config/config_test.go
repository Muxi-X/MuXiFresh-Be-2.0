package config

import (
	"reflect"
	"testing"

	"github.com/zeromicro/go-zero/zrpc"
	"sigs.k8s.io/yaml"
)

func TestApplyInfraPreservesAllTaskRPCClientIdentities(t *testing.T) {
	const service = `Name: fixture-task
Port: 18080
AssignmentConf:
  Etcd:
    Key: fixture.assignment.rpc
  Middlewares:
    Timeout: false
SubmissionConf:
  Etcd:
    Key: fixture.submission.rpc
CommentConf:
  Etcd:
    Key: fixture.comment.rpc
UserConf:
  Etcd:
    Key: fixture.user.rpc
Middlewares:
  Recover: false
`
	const shared = `Etcd:
  Hosts: [fixture-etcd.invalid:2379]
Middlewares:
  Recover: true
  Timeout: true
  Duration: true
`

	var c Config
	if err := yaml.Unmarshal([]byte(service), &c); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte(shared), &c.Infra); err != nil {
		t.Fatal(err)
	}
	c.ApplyInfra()

	if !c.Middlewares.Recover || !c.Middlewares.Timeout {
		t.Fatal("shared server middleware not applied")
	}
	for _, client := range []struct {
		name string
		conf zrpc.RpcClientConf
	}{
		{"assignment", c.AssignmentConf},
		{"submission", c.SubmissionConf},
		{"comment", c.CommentConf},
		{"user", c.UserConf},
	} {
		t.Run(client.name, func(t *testing.T) {
			if client.conf.Etcd.Key != "fixture."+client.name+".rpc" ||
				!reflect.DeepEqual(client.conf.Etcd.Hosts, []string{"fixture-etcd.invalid:2379"}) {
				t.Fatal("shared connection or service-owned key changed")
			}
			if client.conf.Middlewares != (zrpc.ClientMiddlewaresConf{}) {
				t.Fatal("RPC client middlewares must remain service-owned")
			}
		})
	}
}
