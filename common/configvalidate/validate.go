// Package configvalidate collects field-specific, value-free startup diagnostics.
// It validates only the service's actual dependencies after ApplyInfra; it does
// not populate defaults, mutate a configuration, or contact external services.
package configvalidate

import (
	"fmt"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"MuXiFresh-Be-2.0/common/infra"
	"github.com/zeromicro/go-zero/core/discov"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/zrpc"
	"go.mongodb.org/mongo-driver/x/mongo/driver/connstring"
)

// Problem deliberately contains identifiers and a static requirement, never the
// rejected configuration value or a downstream parser error.
type Problem struct {
	DataID      string
	Field       string
	Requirement string
}

type Error struct {
	Service  string
	Problems []Problem
}

func (e *Error) Error() string {
	parts := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		parts = append(parts, fmt.Sprintf("data ID %q field %s: %s", p.DataID, p.Field, p.Requirement))
	}
	return fmt.Sprintf("service %q startup configuration invalid: %s", e.Service, strings.Join(parts, "; "))
}

type Validator struct {
	service, infra string
	problems       []Problem
}

func New(serviceDataID, infraDataID string) *Validator {
	return &Validator{service: serviceDataID, infra: infraDataID}
}

// ServiceField and InfraField report only static field paths and requirements;
// never pass configuration values or errors from parsers/vendors here.
func (v *Validator) ServiceField(field, requirement string) {
	v.problems = append(v.problems, Problem{v.service, field, requirement})
}

func (v *Validator) InfraField(field, requirement string) {
	// The infra Data ID owns these fields. With only a service document, the
	// same effective configuration lives under its embedded Infra field.
	if v.infra == "" {
		v.ServiceField("Infra."+field, requirement)
		return
	}
	for _, p := range v.problems {
		if p.DataID == v.infra && p.Field == field && p.Requirement == requirement {
			return
		}
	}
	v.problems = append(v.problems, Problem{v.infra, field, requirement})
}

func (v *Validator) Err() error {
	if len(v.problems) == 0 {
		return nil
	}
	return &Error{Service: v.service, Problems: append([]Problem(nil), v.problems...)}
}

func nonBlank(s string) bool { return strings.TrimSpace(s) != "" }

// ValidPort checks a concrete TCP port; an ephemeral zero is not a deployable
// listener or upstream in Fresh's static service routing.
func ValidPort(port int) bool { return port > 0 && port <= 65535 }

// ValidHost checks an unbracketed IP (including an IPv6 zone for TCP
// listeners) or a hostname without doing DNS. Permit non-public/internal DNS
// labels, including underscores, trailing dots and Unicode letters.
func ValidHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return strings.IndexFunc(host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
	}
	if host == "" {
		return false
	}
	return strings.IndexFunc(host, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-", r)
	}) < 0
}

func decimalPort(port string) bool {
	if port == "" || strings.IndexFunc(port, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && ValidPort(n)
}

func (v *Validator) REST(c rest.RestConf) {
	if !nonBlank(c.Name) {
		v.ServiceField("Name", "required")
	}
	if !ValidPort(c.Port) {
		v.ServiceField("Port", "must be a TCP port between 1 and 65535")
	}
	if c.CpuThreshold < 0 || c.CpuThreshold > 1000 {
		v.ServiceField("CpuThreshold", "must be between 0 and 1000")
	}
	if c.CertFile != "" || c.KeyFile != "" {
		if !nonBlank(c.CertFile) {
			v.ServiceField("CertFile", "required with KeyFile")
		}
		if !nonBlank(c.KeyFile) {
			v.ServiceField("KeyFile", "required with CertFile")
		}
	}
}

func (v *Validator) RPCServer(c zrpc.RpcServerConf) {
	if !nonBlank(c.Name) {
		v.ServiceField("Name", "required")
	}
	host, port, err := net.SplitHostPort(c.ListenOn)
	if err != nil || !decimalPort(port) || (host != "" && !ValidHost(host)) {
		v.ServiceField("ListenOn", "must contain a host (or empty bind host) and TCP port between 1 and 65535")
	}
	if c.CpuThreshold < 0 || c.CpuThreshold > 1000 {
		v.ServiceField("CpuThreshold", "must be between 0 and 1000")
	}
	// With shared hosts or an explicit key, failing to register is almost
	// certainly a configuration mistake. With neither, direct listening is
	// supported and does not require infra etcd.
	if len(c.Etcd.Hosts) > 0 || c.Etcd.Key != "" {
		v.etcd("Etcd", c.Etcd)
	}
	if c.Auth {
		v.redis("Redis", c.Redis.RedisConf, v.ServiceField)
		if !nonBlank(c.Redis.Key) {
			v.ServiceField("Redis.Key", "required when Auth is enabled")
		}
	}
}

func (v *Validator) RPCClient(field string, c zrpc.RpcClientConf) {
	// Match go-zero's BuildTarget precedence exactly. Shared etcd fields are
	// irrelevant for a direct Endpoints/Target client.
	if len(c.Endpoints) > 0 {
		for i, endpoint := range c.Endpoints {
			if !nonBlank(endpoint) {
				v.ServiceField(fmt.Sprintf("%s.Endpoints[%d]", field, i), "required")
			}
		}
	} else if c.Target != "" {
		if !nonBlank(c.Target) {
			v.ServiceField(field+".Target", "required")
		}
	} else {
		v.etcd(field+".Etcd", c.Etcd)
	}
	// App/Token remain optional compatibility fields. Partial legacy settings
	// do not activate go-zero credentials; shared RpcAuth is checked separately.
}

func (v *Validator) etcd(field string, c discov.EtcdConf) {
	if !nonBlank(c.Key) {
		v.ServiceField(field+".Key", "required for etcd discovery/registration")
	}
	if len(c.Hosts) == 0 {
		v.InfraField("Etcd.Hosts", "required for etcd discovery/registration")
	}
	for i, host := range c.Hosts {
		if !nonBlank(host) {
			v.InfraField(fmt.Sprintf("Etcd.Hosts[%d]", i), "required")
		}
	}
	if (c.User != "") != (c.Pass != "") {
		if c.User == "" {
			v.InfraField("Etcd.User", "required with Etcd.Pass")
		} else {
			v.InfraField("Etcd.Pass", "required with Etcd.User")
		}
	}
	if c.CertFile != "" || c.CertKeyFile != "" || c.CACertFile != "" {
		for _, p := range []struct{ field, value string }{{"Etcd.CertFile", c.CertFile}, {"Etcd.CertKeyFile", c.CertKeyFile}, {"Etcd.CACertFile", c.CACertFile}} {
			if !nonBlank(p.value) {
				v.InfraField(p.field, "required for etcd TLS")
			}
		}
	}
}

func (v *Validator) JWT(field, secret string) {
	// Identical lower bound to go-zero WithJwt. No new secret-strength rule.
	if len(secret) < 8 {
		v.ServiceField(field, "must contain at least 8 bytes")
	}
}

func (v *Validator) Positive(field string, value int64) {
	if value <= 0 {
		v.ServiceField(field, "must be positive")
	}
}

func (v *Validator) RpcAuth(c infra.RpcAuthConf) {
	if c.Token == "" {
		v.InfraField("RpcAuth.Token", "required")
	}
}

func (v *Validator) MongoDB(c infra.MongoDBConf) {
	if !validMongoURI(c.URL) {
		v.InfraField("MongoDB.URL", "must be a valid mongodb:// or mongodb+srv:// connection URI")
	}
	if !nonBlank(c.DB) {
		v.InfraField("MongoDB.DB", "required")
	}
}

func validMongoURI(uri string) bool {
	if strings.HasPrefix(uri, "mongodb://") {
		// The standard scheme's driver parser has no SRV DNS work and
		// validates malformed options, hosts and connection syntax locally.
		_, err := connstring.ParseAndValidate(uri)
		return err == nil
	}
	if strings.HasPrefix(uri, "mongodb+srv://") {
		// The driver performs DNS for SRV; avoid introducing external calls
		// into pure startup validation. Leave DNS/options to actual connection.
		u, err := url.Parse(uri)
		return err == nil && nonBlank(u.Hostname()) && u.Port() == "" && !strings.Contains(u.Hostname(), ",") && u.Fragment == ""
	}
	return false
}

func (v *Validator) Redis(c redis.RedisConf) { v.redis("Redis", c, v.InfraField) }

func (v *Validator) redis(field string, c redis.RedisConf, add func(string, string)) {
	if !nonBlank(c.Host) {
		add(field+".Host", "required")
	}
	if c.Type != redis.NodeType && c.Type != redis.ClusterType {
		add(field+".Type", "must be node or cluster")
	}
}

func (v *Validator) SMTP(c infra.SMTPConf) {
	if !nonBlank(c.Host) {
		v.InfraField("SMTP.Host", "required")
	}
	// Match net.Dial's local TCP service-name resolution (e.g. smtp) as
	// well as numeric ports, without contacting the configured mail server.
	if !nonBlank(c.Port) {
		v.InfraField("SMTP.Port", "required")
	} else if port, err := net.LookupPort("tcp", c.Port); err != nil || !ValidPort(port) {
		v.InfraField("SMTP.Port", "must be a valid TCP port or service name")
	}
	// The same value is passed to the SMTP auth mechanism and sender
	// address. Match the sender parser without rewriting the auth username.
	if _, err := mail.ParseAddress(c.UserName); err != nil {
		v.InfraField("SMTP.UserName", "must be a valid sender address")
	}
	if c.Password == "" {
		v.InfraField("SMTP.Password", "required")
	}
}

func (v *Validator) ObjectStorage(c infra.ObjectStorageConf) {
	for _, p := range []struct{ field, value string }{{"AccessKey", c.AccessKey}, {"SecretKey", c.SecretKey}, {"BucketName", c.BucketName}, {"DomainName", c.DomainName}} {
		if !nonBlank(p.value) {
			v.InfraField("ObjectStorage."+p.field, "required")
		}
	}
}
