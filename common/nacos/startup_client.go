package nacos

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/common/logger"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

// SDK v2.3.6 writes successful config content to CacheDir even when snapshot
// fallback is disabled. It also checks failover files before contacting the
// server. Each startup load therefore owns a fresh, private directory (0700)
// and removes it after CloseClient. A kill/crash can leave a private orphan;
// future loads never reuse that path. No persistent failover is allowed.
type startupClient struct {
	config_client.IConfigClient
	cacheDir string
	once     sync.Once
	closeErr error
}

func (c *startupClient) close() error {
	c.once.Do(func() {
		c.IConfigClient.CloseClient()
		if err := os.RemoveAll(c.cacheDir); err != nil {
			c.closeErr = errors.New("clean up private Nacos startup cache failed (details omitted)")
			log.Print(c.closeErr)
		}
	})
	return c.closeErr
}

func (c *startupClient) CloseClient() { _ = c.close() }

// The SDK uses a process-global logger and some failure paths interpolate
// complete config contents. These services only use Nacos at startup, so
// suppress raw messages and keep one value-free warning/error signal per
// process. Application errors separately identify the affected Data ID.
type redactedSDKLogger struct {
	warnOnce, errorOnce sync.Once
	output              func(string)
}

func (l *redactedSDKLogger) Info(...interface{})  {}
func (l *redactedSDKLogger) Debug(...interface{}) {}
func (l *redactedSDKLogger) Warn(...interface{}) {
	l.warnOnce.Do(func() { l.output("Nacos SDK warning (details omitted)") })
}
func (l *redactedSDKLogger) Error(...interface{}) {
	l.errorOnce.Do(func() { l.output("Nacos SDK error (details omitted)") })
}
func (l *redactedSDKLogger) Infof(string, ...interface{})  {}
func (l *redactedSDKLogger) Debugf(string, ...interface{}) {}
func (l *redactedSDKLogger) Warnf(string, ...interface{})  { l.Warn() }
func (l *redactedSDKLogger) Errorf(string, ...interface{}) { l.Error() }
func (l *redactedSDKLogger) Close() error                  { return nil }

var sdkLoggerOnce sync.Once

func newNacosClient() (*startupClient, error) {
	namespace := os.Getenv("NACOS_NAMESPACE")
	if !safeCacheComponent(namespace) {
		return nil, errors.New("Nacos namespace contains an unsafe cache path character (details omitted)")
	}
	// In pinned v2.3.6 InitLogger returns without replacing a non-nil
	// logger; install before constructing the first client. LogDir below is
	// also private as defense in depth.
	sdkLoggerOnce.Do(func() { logger.SetLogger(&redactedSDKLogger{output: func(message string) { log.Print(message) }}) })
	cacheDir, err := os.MkdirTemp("", "muxi-nacos-startup-")
	if err != nil {
		return nil, errors.New("create private Nacos startup cache failed (details omitted)")
	}
	serverConfigs := []constant.ServerConfig{{IpAddr: os.Getenv("NACOS_ADDR"), Port: 8848}}
	clientConfig := constant.ClientConfig{
		NamespaceId:         namespace,
		Username:            os.Getenv("NACOS_USERNAME"),
		Password:            os.Getenv("NACOS_PASSWORD"),
		TimeoutMs:           5000,
		CacheDir:            cacheDir,
		LogDir:              filepath.Join(cacheDir, "log"),
		LogLevel:            "warn",
		DisableUseSnapShot:  true,
		NotLoadCacheAtStart: true,
	}
	client, err := clients.NewConfigClient(vo.NacosClientParam{ServerConfigs: serverConfigs, ClientConfig: &clientConfig})
	if err != nil {
		if cleanupErr := os.RemoveAll(cacheDir); cleanupErr != nil {
			log.Print("clean up private Nacos startup cache failed (details omitted)")
		}
		return nil, errors.New("initialize Nacos client failed (details omitted)")
	}
	return &startupClient{IConfigClient: client, cacheDir: cacheDir}, nil
}
