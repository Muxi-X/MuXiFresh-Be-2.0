package nacos

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/cache"
	"github.com/nacos-group/nacos-sdk-go/v2/common/logger"
	"github.com/nacos-group/nacos-sdk-go/v2/util"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

// Run against a disposable Nacos server bound to loopback ports 8848/9848.
// Set NACOS_TEST_USERNAME and NACOS_TEST_PASSWORD to its test credentials.
func TestNacosIntegration(t *testing.T) {
	if os.Getenv("NACOS_INTEGRATION_TEST") != "1" {
		t.Skip("requires a disposable local Nacos server")
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("NACOS_ADDR", "127.0.0.1")
	t.Setenv("NACOS_NAMESPACE", "")
	t.Setenv("NACOS_USERNAME", os.Getenv("NACOS_TEST_USERNAME"))
	t.Setenv("NACOS_PASSWORD", os.Getenv("NACOS_TEST_PASSWORD"))
	group := "MUXI_TEST_" + uuid.NewString()
	t.Setenv("NACOS_GROUP", group)
	t.Setenv("NACOS_INFRA_GROUP", "")
	t.Setenv("NACOS_INFRA_DATA_ID", "")

	client, err := newNacosClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseClient()
	if st, err := os.Stat(client.cacheDir); err != nil || st.Mode().Perm() != 0700 {
		t.Fatal("startup cache is not private")
	}
	for _, fixture := range []struct{ dataID, content string }{
		{"service", "Name: service\nShared: service\n"},
		{"write-error", "Name: private-log-sentinel\n"},
		{"infra", "Shared: infra\nEtcd:\n  Hosts: [127.0.0.1:1]\nMongoDB:\n  URL: mongodb://127.0.0.1:1\n  DB: fixture_db\nRpcAuth:\n  Token: fixture-token\nMiddlewares:\n  Recover: true\n"},
		{"valid-api", "Name: fixture-api\nPort: 18080\nTimeout: 0\nMiddlewares:\n  Recover: false\nUserConf:\n  Etcd:\n    Key: fixture.rpc\n"},
		{"invalid-api", "Name: fixture-api\nPort: 0\nUserConf:\n  Etcd:\n    Key: fixture.rpc\n"},
		{"malformed-api", "Name: fixture-api\nPort: secret-decode-sentinel\n"},
		{"form-rpc", "Name: fixture-form-rpc\nListenOn: 127.0.0.1:19091\nEtcd:\n  Key: fixture.form.rpc\n"},
	} {
		ok, err := client.PublishConfig(vo.ConfigParam{DataId: fixture.dataID, Group: group, Content: fixture.content})
		if err != nil || !ok {
			t.Fatalf("publish fixture %s: ok=%v err=%v", fixture.dataID, ok, err)
		}
		dataID := fixture.dataID
		defer client.DeleteConfig(vo.ConfigParam{DataId: dataID, Group: group})
	}
	// Verify the real SDK honors our logger after NewConfigClient, and
	// exercise its write failure path (normally embeds complete config).
	faultClient, err := newNacosClient()
	if err != nil {
		t.Fatal(err)
	}
	defer faultClient.CloseClient()
	if _, ok := logger.GetLogger().(*redactedSDKLogger); !ok {
		t.Fatal("SDK replaced the redacted startup logger")
	}
	faultPath := cache.GetFileName(util.GetConfigCacheKey("write-error", group, ""), filepath.Join(faultClient.cacheDir, "config"))
	if err := os.MkdirAll(faultPath, 0700); err != nil {
		t.Fatal("prepare synthetic cache write failure")
	}
	capture, err := os.CreateTemp(t.TempDir(), "sdk-output-")
	if err != nil {
		t.Fatal(err)
	}
	defer capture.Close()
	oldWriter := log.Writer()
	log.SetOutput(capture)
	content, fetchErr := faultClient.GetConfig(vo.ConfigParam{DataId: "write-error", Group: group})
	log.SetOutput(oldWriter)
	if fetchErr != nil || content != "Name: private-log-sentinel\n" {
		t.Fatal("synthetic remote config should succeed even when its cache write fails")
	}
	captured, err := os.ReadFile(capture.Name())
	if err != nil || strings.Contains(string(captured), "private-log-sentinel") {
		t.Fatal("SDK output leaked synthetic sentinel")
	}
	if entries, err := os.ReadDir(filepath.Join(faultClient.cacheDir, "log")); err == nil && len(entries) != 0 {
		t.Fatal("SDK created a raw log file despite installed redacted logger")
	}
	faultDir := faultClient.cacheDir
	if err := faultClient.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(faultDir); !os.IsNotExist(err) {
		t.Fatal("fault client's private cache not removed")
	}
	var target struct{ Name, Shared string }
	if err := LoadService("service", &target, &target); err != nil {
		t.Fatal(err)
	}
	if target.Name != "service" || target.Shared != "infra" {
		t.Fatalf("unexpected config: %+v", target)
	}
	if err := LoadService("missing", &target); err == nil {
		t.Fatal("missing remote configuration must fail")
	}
	var c contractAPIConfig
	if err := LoadService("valid-api", &c, &c.Infra); err != nil {
		t.Fatal(err)
	}
	if len(c.UserConf.Etcd.Hosts) != 1 || !c.Middlewares.Recover || c.Timeout != 0 {
		t.Fatal("real Nacos startup did not preserve overlay and zero/false semantics")
	}
	var invalid contractAPIConfig
	if err := LoadService("invalid-api", &invalid, &invalid.Infra); err == nil || !strings.Contains(err.Error(), "field Port") || !strings.Contains(err.Error(), "invalid-api") {
		t.Fatalf("missing redacted startup validation: %v", err)
	}
	var malformed contractAPIConfig
	if err := LoadService("malformed-api", &malformed, &malformed.Infra); err == nil || !strings.Contains(err.Error(), "malformed-api") || strings.Contains(err.Error(), "secret-decode-sentinel") {
		t.Fatalf("malformed fixture did not fail safely")
	}
	// Run an actual candidate binary, not only a synthetic config type.
	// form-rpc normally ensures MongoDB indexes before starting; the fixture
	// infra points to local closed ports. Successful --check-config proves
	// no database setup, service registration or server startup was attempted.
	binary := filepath.Join(t.TempDir(), "form-rpc")
	buildCtx, cancelBuild := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelBuild()
	build := exec.CommandContext(buildCtx, "go", "build", "-o", binary, "./app/form/rpc")
	build.Dir = filepath.Join("..", "..")
	if err := build.Run(); err != nil {
		t.Fatalf("build candidate form-rpc: %v", err)
	}
	checkCtx, cancelCheck := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelCheck()
	output, err := exec.CommandContext(checkCtx, binary, "--check-config").CombinedOutput()
	if err != nil || !strings.Contains(string(output), `service "form-rpc" configuration validation passed`) || strings.Contains(string(output), "Starting rpc server") {
		t.Fatalf("candidate preflight did not exit safely: %v", err)
	}
	// An invalid service config must exit with only a safe diagnostic, not
	// panic or run normal startup. The fixture value is intentionally secret-like.
	ok, err := client.PublishConfig(vo.ConfigParam{DataId: "form-rpc", Group: group, Content: "Name: fixture-form-rpc\nListenOn: private-listen-sentinel\nEtcd:\n  Key: fixture.form.rpc\n"})
	if err != nil || !ok {
		t.Fatal("publish invalid preflight fixture")
	}
	failCtx, cancelFail := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelFail()
	output, err = exec.CommandContext(failCtx, binary, "--check-config").CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 1 || !strings.Contains(string(output), "field ListenOn") || strings.Contains(string(output), "private-listen-sentinel") || strings.Contains(string(output), "panic:") {
		t.Fatal("candidate preflight must exit 1 with safe field diagnostic")
	}
	// Fixture-publishing client is still alive; each short-lived app load
	// must have removed its separate cache on success and failure.
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "muxi-nacos-startup-") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("startup caches not cleaned up after loads: %d", count)
	}
	// Publisher's deferred DeleteConfig operations must precede its close.
}
