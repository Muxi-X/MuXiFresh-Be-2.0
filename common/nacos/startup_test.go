package nacos

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/common/configvalidate"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

type fixtureGetter map[string]string

func (f fixtureGetter) GetConfig(p vo.ConfigParam) (string, error) { return f[p.DataId], nil }

type rejectedGetter struct{ err error }

func (f rejectedGetter) GetConfig(vo.ConfigParam) (string, error) { return "", f.err }

func TestLoadServiceValidatesEffectiveConfig(t *testing.T) {
	t.Setenv("NACOS_GROUP", "test")
	t.Setenv("NACOS_INFRA_DATA_ID", "shared-fixture")
	// These values intentionally depend on service/infra being decoded into
	// distinct locations, then ApplyInfra copying the effective shared fields.
	f := fixtureGetter{
		"fixture-api": `Name: fixture-api
Port: 18080
Timeout: 0
Middlewares:
  Recover: false
  Trace: true
UserConf:
  Etcd:
    Key: fixture.rpc
    Hosts: [ignored.invalid:2379]
  Timeout: 0
  Middlewares:
    Timeout: false
Infra:
  Middlewares:
    Log: true
  RpcAuth:
    Token: fixture-legacy-token
`,
		"shared-fixture": `Etcd:
  Hosts: [fixture-etcd.invalid:2379]
Middlewares:
  Recover: true
  Trace: false
RpcAuth:
  Token: fixture-shared-token
`,
	}
	Load := func(opts ...LoadOption) error { return loadFrom(f, opts...) }
	var actual contractAPIConfig
	if err := loadService("fixture-api", &actual, Load, &actual.Infra); err != nil {
		t.Fatal(err)
	}
	if len(actual.UserConf.Etcd.Hosts) != 1 || actual.UserConf.Etcd.Hosts[0] != "fixture-etcd.invalid:2379" || actual.Infra.RpcAuth.Token != "fixture-shared-token" {
		t.Fatal("required infra-only fields not applied")
	}
	if !actual.Middlewares.Recover || !actual.Middlewares.Trace || !actual.Middlewares.Log || actual.Timeout != 0 || actual.UserConf.Timeout != 0 || actual.UserConf.Middlewares.Timeout {
		t.Fatal("validation changed explicit zero/false or true-only merge")
	}
	// Explicit empty infra credentials override legacy embedded values, so
	// validating only before overlay would incorrectly let this start.
	f["shared-fixture"] = `Etcd:
  Hosts: []
RpcAuth:
  Token: ""
`
	actual = contractAPIConfig{}
	err := loadService("fixture-api", &actual, Load, &actual.Infra)
	var validationErr *configvalidate.Error
	if !errors.As(err, &validationErr) || validationErr.Service != "fixture-api" {
		t.Fatalf("expected validation error, got %v", err)
	}
	fields := map[string]bool{}
	for _, p := range validationErr.Problems {
		if p.DataID != "shared-fixture" {
			t.Fatal("wrong data ID for infra field")
		}
		fields[p.Field] = true
	}
	if len(fields) != 2 || !fields["Etcd.Hosts"] || !fields["RpcAuth.Token"] {
		t.Fatalf("unexpected diagnostics: %v", err)
	}
	if strings.Contains(err.Error(), "fixture-legacy-token") || strings.Contains(err.Error(), "ignored.invalid") {
		t.Fatal("startup diagnostics leaked input")
	}
}

func TestLoadServiceRejectsUnknownNonemptyDocument(t *testing.T) {
	t.Setenv("NACOS_GROUP", "test")
	t.Setenv("NACOS_INFRA_DATA_ID", "shared-fixture")
	f := fixtureGetter{"fixture-api": "Typo: fixture\n", "shared-fixture": "Typo: fixture\n"}
	var actual contractAPIConfig
	err := loadService("fixture-api", &actual, func(opts ...LoadOption) error { return loadFrom(f, opts...) }, &actual.Infra)
	if err == nil || !strings.Contains(err.Error(), "field Name") || !strings.Contains(err.Error(), "field Port") || !strings.Contains(err.Error(), "field UserConf.Etcd.Key") || !strings.Contains(err.Error(), "field RpcAuth.Token") {
		t.Fatalf("missing field diagnostics: %v", err)
	}
}

func TestFetchAndDecodeErrorsOmitValues(t *testing.T) {
	const sentinel = "DO-NOT-PRINT-FIXTURE-VALUE"
	t.Setenv("NACOS_GROUP", "test")
	for _, tc := range []struct {
		name  string
		get   configGetter
		field string
	}{
		{"fetch", rejectedGetter{errors.New(sentinel)}, ""},
		{"timeout", rejectedGetter{context.DeadlineExceeded}, ""},
		{"malformed", fixtureGetter{"fixture-api": "Name: [" + sentinel}, ""},
		{"type", fixtureGetter{"fixture-api": "Port: " + sentinel}, "Port"},
		{"nested-type", fixtureGetter{"fixture-api": "UserConf:\n  Timeout: " + sentinel}, "UserConf.Timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actual contractAPIConfig
			err := loadService("fixture-api", &actual, func(opts ...LoadOption) error { return loadFrom(tc.get, opts...) }, &actual.Infra)
			if err == nil || strings.Contains(err.Error(), sentinel) || !strings.Contains(err.Error(), `service "fixture-api"`) || !strings.Contains(err.Error(), `data ID "fixture-api"`) {
				t.Fatal("load failed without safe service/Data ID diagnostics")
			}
			if tc.field != "" && !strings.Contains(err.Error(), "field "+tc.field) {
				t.Fatalf("expected safe decoded field %s: %v", tc.field, err)
			}
		})
	}
}

func TestRedactedSDKLogger(t *testing.T) {
	const sentinel = "DO-NOT-PRINT-FIXTURE-VALUE"
	var logged []string
	l := &redactedSDKLogger{output: func(s string) { logged = append(logged, s) }}
	l.Info(sentinel)
	l.Infof("%s", sentinel)
	l.Debug(sentinel)
	l.Debugf(sentinel)
	l.Warn(sentinel)
	l.Warnf("%s", sentinel)
	l.Error(sentinel)
	l.Errorf(sentinel)
	if len(logged) != 2 || strings.Contains(strings.Join(logged, "\n"), sentinel) {
		t.Fatal("SDK logger failed to bound and redact output")
	}
}

type fakeCloseClient struct {
	config_client.IConfigClient
	closed  int
	atClose func()
}

func (c *fakeCloseClient) CloseClient() { c.closed++; c.atClose() }

func TestStartupCacheRemovedAfterClientClose(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "synthetic-cache"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	f := &fakeCloseClient{atClose: func() {
		if _, err := os.Stat(dir); err != nil {
			t.Fatal("cache removed before client shutdown")
		}
	}}
	client := &startupClient{IConfigClient: f, cacheDir: dir}
	if err := client.close(); err != nil {
		t.Fatal(err)
	}
	client.CloseClient()
	if f.closed != 1 {
		t.Fatal("client shutdown not idempotent")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("startup cache still exists")
	}
}

func TestStartupCacheCreationFailureOmitsDetails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fixture-private-path")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", file)
	_, err := newNacosClient()
	if err == nil || strings.Contains(err.Error(), file) {
		t.Fatal("private cache initialization failed without safe error")
	}
}

func TestUnsafeCacheIdentifiersNeverGetFetched(t *testing.T) {
	// Regression for the pinned SDK concatenating DataID@@Group@@Namespace
	// into a local cache/failover filename without escaping path separators.
	const sentinel = "fixture/not-a-cache-component"
	for _, opt := range []LoadOption{
		{DataId: sentinel, Group: "fixture", Target: &struct{}{}},
		{DataId: "fixture", Group: sentinel, Target: &struct{}{}},
	} {
		err := loadFrom(rejectedGetter{errors.New("unexpected remote fetch")}, opt)
		if err == nil || !strings.Contains(err.Error(), "unsafe cache path") || strings.Contains(err.Error(), sentinel) {
			t.Fatal("unsafe cache identifier not rejected before query")
		}
	}
	t.Setenv("NACOS_NAMESPACE", sentinel)
	if _, err := newNacosClient(); err == nil || !strings.Contains(err.Error(), "unsafe cache path") || strings.Contains(err.Error(), sentinel) {
		t.Fatal("unsafe namespace not rejected before client init")
	}
}
