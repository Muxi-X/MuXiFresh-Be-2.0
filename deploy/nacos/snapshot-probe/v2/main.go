// Integration-only raw v2 SDK probe. Never run against production.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/cache"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/common/logger"
	"github.com/nacos-group/nacos-sdk-go/v2/util"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"go.uber.org/zap"
)

func main() {
	if len(os.Args) != 4 || os.Getenv("SNAPSHOT_FIXTURE") != "1" {
		os.Exit(2)
	}
	dir, id, op := os.Args[1], os.Args[2], os.Args[3]
	private := op == "private_get"
	if private {
		// Same fresh-cache mitigation proposed for the application; the
		// SDK's process-global logger must not retain untrusted messages.
		tmp, err := os.MkdirTemp(dir, "private-")
		if err != nil {
			os.Exit(3)
		}
		dir = tmp
		defer os.RemoveAll(dir)
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0700 {
			os.Exit(3)
		}
		logger.SetLogger(&logger.NacosLogger{SugaredLogger: zap.NewNop().Sugar()})
	}
	cc := constant.ClientConfig{Username: os.Getenv("SNAPSHOT_USERNAME"), Password: os.Getenv("SNAPSHOT_PASSWORD"),
		TimeoutMs: 1000, LogLevel: "error", CacheDir: filepath.Join(dir, "cache"),
		LogDir: filepath.Join(dir, "log"), NotLoadCacheAtStart: true,
		DisableUseSnapShot: os.Getenv("SNAPSHOT_DISABLED") == "1"}
	c, err := clients.NewConfigClient(vo.NacosClientParam{ClientConfig: &cc,
		ServerConfigs: []constant.ServerConfig{{IpAddr: "127.0.0.1", Port: 8848}}})
	result := map[string]any{}
	if err != nil {
		result["result"] = "init_error"
	} else {

		param := vo.ConfigParam{DataId: id, Group: "SNAPSHOT_FIXTURE", Content: "Value: fixture-old\n"}
		switch op {
		case "get", "failover", "write_error", "private_get":
			if op == "failover" {
				path := cache.GetConfigFailOverContentFileName(util.GetConfigCacheKey(id, param.Group, ""), filepath.Join(dir, "cache", "config"))
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					os.Exit(3)
				}
				if err := os.WriteFile(path, []byte("Value: fixture-failover\n"), 0600); err != nil {
					os.Exit(3)
				}
			}
			if op == "write_error" {
				// Existing directory at the expected file path causes a
				// deterministic write error, even for privileged test users.
				path := cache.GetFileName(util.GetConfigCacheKey(id, param.Group, ""), filepath.Join(dir, "cache", "config"))
				if err := os.MkdirAll(path, 0700); err != nil {
					os.Exit(3)
				}
			}
			content, err := c.GetConfig(param)
			result["result"] = classify(content, err)
		case "publish":
			ok, err := c.PublishConfig(param)
			result["result"] = "error"
			if ok && err == nil {
				result["result"] = "ok"
			}
		case "delete":
			ok, err := c.DeleteConfig(param)
			result["result"] = "error"
			if ok && err == nil {
				result["result"] = "ok"
			}
		default:
			os.Exit(2)
		}
		c.CloseClient()
	}
	if private {
		if err := os.RemoveAll(dir); err != nil {
			os.Exit(3)
		}
		time.Sleep(100 * time.Millisecond)
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			os.Exit(3)
		}
	}
	out, _ := json.Marshal(result)
	fmt.Println("PROBE_RESULT " + string(out))
}

func classify(content string, err error) string {
	if err != nil {
		return "error"
	}
	if content == "" {
		return "empty"
	}
	if content == "Value: fixture-old\n" {
		return "old"
	}
	if content == "Value: fixture-failover\n" {
		return "failover"
	}
	return "unexpected"
}
