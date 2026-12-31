// Integration-only raw v1 SDK probe. Never run against production.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nacos-group/nacos-sdk-go/clients"
	"github.com/nacos-group/nacos-sdk-go/common/constant"
	"github.com/nacos-group/nacos-sdk-go/vo"
)

func main() {
	if len(os.Args) != 4 || os.Getenv("SNAPSHOT_FIXTURE") != "1" {
		os.Exit(2)
	}
	dir, id, op := os.Args[1], os.Args[2], os.Args[3]
	cc := constant.ClientConfig{Username: os.Getenv("SNAPSHOT_USERNAME"), Password: os.Getenv("SNAPSHOT_PASSWORD"),
		TimeoutMs: 1000, LogLevel: "error", CacheDir: filepath.Join(dir, "cache"),
		LogDir: filepath.Join(dir, "log"), NotLoadCacheAtStart: true}
	c, err := clients.NewConfigClient(vo.NacosClientParam{ClientConfig: &cc,
		ServerConfigs: []constant.ServerConfig{{IpAddr: "127.0.0.1", Port: 8848}}})
	result := map[string]any{}
	if err != nil {
		result["result"] = "init_error"
	} else {
		param := vo.ConfigParam{DataId: id, Group: "SNAPSHOT_FIXTURE"}
		switch op {
		case "get":
			content, err := c.GetConfig(param)
			result["result"] = classify(content, err)
		default:
			os.Exit(2)
		}
	}
	out, _ := json.Marshal(result)
	fmt.Println("PROBE_RESULT " + string(out))
}

func classify(content string, err error) string {
	if err != nil {
		if strings.Contains(err.Error(), "forbidden") {
			return "forbidden"
		}
		if strings.Contains(err.Error(), "both server and cache fail") {
			return "remote_cache_error"
		}
		return "error"
	}
	if content == "" {
		return "empty"
	}
	if content == "Value: fixture-old\n" {
		return "old"
	}
	return "unexpected"
}
