package nacos

import (
	"reflect"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/common/configvalidate"
	"MuXiFresh-Be-2.0/common/infra"

	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
)

// These fixtures pin the actual behavior of Nacos's YAML loader, separately
// from go-zero's configuration loader. They use synthetic data only; changing
// these expectations requires an explicit configuration migration decision.
func TestRESTConfigDefaultsAreNotAppliedByNacosLoader(t *testing.T) {
	const document = "Name: fixture-api\nPort: 18080\n"

	var actual, defaults rest.RestConf
	if err := unmarshalConfig(document, &actual); err != nil {
		t.Fatal(err)
	}
	if err := conf.LoadFromYamlBytes([]byte(document), &defaults); err != nil {
		t.Fatal(err)
	}

	if actual.Host != "" || actual.Mode != "" || actual.MaxConns != 0 ||
		actual.MaxBytes != 0 || actual.Timeout != 0 || actual.CpuThreshold != 0 ||
		actual.Middlewares != (rest.MiddlewaresConf{}) {
		t.Fatal("Nacos unexpectedly populated omitted REST fields")
	}
	if defaults.Host != "0.0.0.0" || defaults.Mode != "pro" || defaults.MaxConns != 10000 ||
		defaults.MaxBytes != 1048576 || defaults.Timeout != 3000 || defaults.CpuThreshold != 900 ||
		!defaults.Middlewares.Recover || !defaults.Middlewares.Timeout ||
		!defaults.Middlewares.MaxBytes || !defaults.Middlewares.Gunzip {
		t.Fatal("go-zero REST defaults changed; re-audit the config contract")
	}
	if actual.Name != defaults.Name || actual.Port != defaults.Port {
		t.Fatal("explicit service fields changed")
	}
}

func TestRESTConfigExplicitFalseAndZeroSurviveBothLoaders(t *testing.T) {
	const document = `Name: fixture-api
Port: 18080
MaxConns: 0
MaxBytes: 0
Timeout: 0
CpuThreshold: 0
Middlewares:
  Recover: false
  Timeout: false
  MaxBytes: false
  Gunzip: false
  Trace: true
`
	loaders := map[string]func(string, *rest.RestConf) error{
		"Nacos": func(s string, c *rest.RestConf) error { return unmarshalConfig(s, c) },
		"go-zero": func(s string, c *rest.RestConf) error {
			return conf.LoadFromYamlBytes([]byte(s), c)
		},
	}
	for name, load := range loaders {
		t.Run(name, func(t *testing.T) {
			var actual rest.RestConf
			if err := load(document, &actual); err != nil {
				t.Fatal(err)
			}
			if actual.MaxConns != 0 || actual.MaxBytes != 0 || actual.Timeout != 0 ||
				actual.CpuThreshold != 0 || actual.Middlewares.Recover || actual.Middlewares.Timeout ||
				actual.Middlewares.MaxBytes || actual.Middlewares.Gunzip || !actual.Middlewares.Trace {
				t.Fatal("explicit false, zero or true lost during decoding")
			}
		})
	}
}

func TestRPCServerConfigDefaultsAreNotAppliedByNacosLoader(t *testing.T) {
	const document = "Name: fixture-rpc\nListenOn: 127.0.0.1:19090\n"

	var actual, defaults zrpc.RpcServerConf
	if err := unmarshalConfig(document, &actual); err != nil {
		t.Fatal(err)
	}
	if err := conf.LoadFromYamlBytes([]byte(document), &defaults); err != nil {
		t.Fatal(err)
	}
	if actual.Health || actual.Timeout != 0 || actual.CpuThreshold != 0 ||
		actual.Middlewares != (zrpc.ServerMiddlewaresConf{}) {
		t.Fatal("Nacos unexpectedly populated omitted RPC server fields")
	}
	if !defaults.Health || defaults.Timeout != 2000 || defaults.CpuThreshold != 900 ||
		!defaults.Middlewares.Recover || !defaults.Middlewares.Stat {
		t.Fatal("go-zero RPC server defaults changed; re-audit the config contract")
	}
}

func TestRPCServerExplicitFalseAndZeroSurviveBothLoaders(t *testing.T) {
	const document = `Name: fixture-rpc
ListenOn: 127.0.0.1:19090
Health: false
Timeout: 0
CpuThreshold: 0
Middlewares:
  Recover: false
  Stat: false
  Trace: true
`
	for name, load := range map[string]func(string, *zrpc.RpcServerConf) error{
		"Nacos": func(s string, c *zrpc.RpcServerConf) error { return unmarshalConfig(s, c) },
		"go-zero": func(s string, c *zrpc.RpcServerConf) error {
			return conf.LoadFromYamlBytes([]byte(s), c)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var actual zrpc.RpcServerConf
			if err := load(document, &actual); err != nil {
				t.Fatal(err)
			}
			if actual.Health || actual.Timeout != 0 || actual.CpuThreshold != 0 ||
				actual.Middlewares.Recover || actual.Middlewares.Stat || !actual.Middlewares.Trace {
				t.Fatal("explicit false, zero or true lost during decoding")
			}
		})
	}
}

func TestRPCClientAndRedisDefaultsAreNotAppliedByNacosLoader(t *testing.T) {
	const clientDocument = "Endpoints: [fixture-rpc.invalid:19090]\n"
	var actual, defaults zrpc.RpcClientConf
	if err := unmarshalConfig(clientDocument, &actual); err != nil {
		t.Fatal(err)
	}
	if err := conf.LoadFromYamlBytes([]byte(clientDocument), &defaults); err != nil {
		t.Fatal(err)
	}
	if actual.Timeout != 0 || actual.KeepaliveTime != 0 ||
		actual.Middlewares != (zrpc.ClientMiddlewaresConf{}) {
		t.Fatal("Nacos unexpectedly populated omitted RPC client fields")
	}
	if defaults.Timeout != 2000 || defaults.KeepaliveTime != 20*time.Second ||
		!defaults.Middlewares.Duration || !defaults.Middlewares.Timeout {
		t.Fatal("go-zero RPC client defaults changed; re-audit the config contract")
	}

	const redisDocument = "Host: fixture-redis.invalid:6379\n"
	var actualRedis, defaultRedis redis.RedisConf
	if err := unmarshalConfig(redisDocument, &actualRedis); err != nil {
		t.Fatal(err)
	}
	if err := conf.LoadFromYamlBytes([]byte(redisDocument), &defaultRedis); err != nil {
		t.Fatal(err)
	}
	if actualRedis.Type != "" || actualRedis.Validate() == nil ||
		defaultRedis.Type != "node" || defaultRedis.Validate() != nil {
		t.Fatal("Redis Type default/validation changed; re-audit the config contract")
	}
}

func TestNacosRPCDurationIsNumericNanosecondsNotGoZeroDurationString(t *testing.T) {
	var actual zrpc.RpcClientConf
	if err := unmarshalConfig("KeepaliveTime: 20000000000", &actual); err != nil {
		t.Fatal(err)
	}
	if actual.KeepaliveTime != 20*time.Second {
		t.Fatal("numeric duration was decoded incorrectly")
	}
	if err := unmarshalConfig("KeepaliveTime: 20s", &actual); err == nil {
		t.Fatal("duration string unexpectedly accepted; re-audit the config contract")
	}

	const explicit = `Endpoints: [fixture-rpc.invalid:19090]
Timeout: 0
KeepaliveTime: 0
Middlewares:
  Timeout: false
  Duration: false
`
	if err := unmarshalConfig(explicit, &actual); err != nil {
		t.Fatal(err)
	}
	if actual.Timeout != 0 || actual.KeepaliveTime != 0 ||
		actual.Middlewares.Timeout || actual.Middlewares.Duration {
		t.Fatal("explicit zero/false was changed")
	}
}

// This representative API shape mirrors the actual production ApplyInfra
// calls. Start with legacy per-service infra values, overlay the infra Data ID,
// and only then apply the connection and middleware settings.
type contractAPIConfig struct {
	rest.RestConf
	Infra    infra.Config
	UserConf zrpc.RpcClientConf
}

func (c *contractAPIConfig) ApplyInfra() {
	c.Infra.ApplyMiddlewares(&c.RestConf)
	c.Infra.ApplyEtcd(&c.UserConf.Etcd)
}

func (c *contractAPIConfig) ValidateStartup(v *configvalidate.Validator) {
	v.REST(c.RestConf)
	v.RPCClient("UserConf", c.UserConf)
	v.RpcAuth(c.Infra.RpcAuth)
}

func TestServiceInfraOverlayAndApplyKeepCurrentContract(t *testing.T) {
	const serviceDoc = `Name: fixture-api
Port: 18080
Middlewares:
  Recover: false
  Trace: true
  Timeout: false
UserConf:
  Etcd:
    Key: fixture.rpc
    Hosts: [obsolete-service.invalid:2379]
  Middlewares:
    Timeout: false
Infra:
  Etcd:
    Hosts: [legacy-inline.invalid:2379]
    User: fixture-user
    Pass: fixture-not-a-password
  Middlewares:
    Trace: true
    Log: true
`
	const infraDoc = `Etcd:
  Hosts: [shared-etcd.invalid:2379]
  User: ""
  Pass: ""
Middlewares:
  Recover: true
  Trace: false
`
	var c contractAPIConfig
	if err := unmarshalConfig(serviceDoc, &c); err != nil {
		t.Fatal(err)
	}
	if err := unmarshalConfig(infraDoc, &c.Infra); err != nil {
		t.Fatal(err)
	}
	c.ApplyInfra()

	if c.UserConf.Etcd.Key != "fixture.rpc" ||
		!reflect.DeepEqual(c.UserConf.Etcd.Hosts, []string{"shared-etcd.invalid:2379"}) ||
		c.UserConf.Etcd.User != "" || c.UserConf.Etcd.Pass != "" {
		t.Fatal("shared Etcd connection did not override service connection while preserving Key")
	}
	// Omission in the second document is an overlay, not replacement.
	if !c.Infra.Middlewares.Log || c.Infra.Middlewares.Trace {
		t.Fatal("infra overlay no longer preserves omitted fields and overrides explicit values")
	}
	// True-only injection: infra true enables a service false; infra false
	// does not clear service true. Unspecified switches remain false.
	if !c.Middlewares.Recover || !c.Middlewares.Trace || !c.Middlewares.Log ||
		c.Middlewares.Timeout || c.Middlewares.Gunzip {
		t.Fatal("server middleware merge no longer follows true-only semantics")
	}
	// Client middleware is deliberately not injected by ApplyInfra.
	if c.UserConf.Middlewares != (zrpc.ClientMiddlewaresConf{}) {
		t.Fatal("RPC client middleware unexpectedly inherited server switches")
	}
}

func TestNonemptyYAMLDoesNotValidateRequiredFields(t *testing.T) {
	var c contractAPIConfig
	if err := unmarshalConfig("UnrecognizedLegacyKey: fixture\n", &c); err != nil {
		t.Fatal(err)
	}
	if c.Name != "" || c.Port != 0 || c.UserConf.Etcd.Key != "" {
		t.Fatal("unknown nonempty mapping unexpectedly filled service fields")
	}
	// YAML decoding alone remains deliberately nonvalidating; the startup
	// entrypoint now validates after ApplyInfra (see startup validation tests).
}
