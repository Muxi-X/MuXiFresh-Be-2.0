package nacos

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

// Run against a disposable Nacos server bound to loopback ports 8848/9848.
// Set NACOS_TEST_USERNAME and NACOS_TEST_PASSWORD to its test credentials.
func TestNacosIntegration(t *testing.T) {
	if os.Getenv("NACOS_INTEGRATION_TEST") != "1" {
		t.Skip("requires a disposable local Nacos server")
	}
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
	for _, fixture := range []struct{ dataID, content string }{
		{"service", "Name: service\nShared: service\n"},
		{"infra", "Shared: infra\n"},
	} {
		ok, err := client.PublishConfig(vo.ConfigParam{DataId: fixture.dataID, Group: group, Content: fixture.content})
		if err != nil || !ok {
			t.Fatalf("publish fixture %s: ok=%v err=%v", fixture.dataID, ok, err)
		}
		dataID := fixture.dataID
		defer client.DeleteConfig(vo.ConfigParam{DataId: dataID, Group: group})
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
}
