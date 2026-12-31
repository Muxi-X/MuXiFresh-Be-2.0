package nacos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"strings"

	"MuXiFresh-Be-2.0/common/configvalidate"

	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"sigs.k8s.io/yaml"
)

const (
	defaultGroup       = "PROD"
	defaultInfraDataID = "infra"
)

type LoadOption struct {
	Group  string
	DataId string
	Target any
}

// Service returns the Nacos load option for a service-owned configuration.
// NACOS_GROUP can override the default group for all services in an
// environment.
func Service(dataID string, target any) LoadOption {
	return LoadOption{
		Group:  valueOrDefault("NACOS_GROUP", defaultGroup),
		DataId: dataID,
		Target: target,
	}
}

// Infra returns the Nacos load option for shared infrastructure. By default it
// uses the service group and the "infra" data ID. Both can be overridden for
// deployments that keep infrastructure in a separate group or data ID.
func Infra(target any) LoadOption {
	group := os.Getenv("NACOS_INFRA_GROUP")
	if group == "" {
		group = valueOrDefault("NACOS_GROUP", defaultGroup)
	}

	return LoadOption{
		Group:  group,
		DataId: valueOrDefault("NACOS_INFRA_DATA_ID", defaultInfraDataID),
		Target: target,
	}
}

type configGetter interface {
	GetConfig(vo.ConfigParam) (string, error)
}

func Load(options ...LoadOption) (err error) {
	client, err := newNacosClient()
	if err != nil {
		return err
	}
	defer func() {
		// A cleanup failure must not silently leave plaintext configuration
		// behind and proceed to startup. Keep a more specific load failure
		// if one already occurred; the close helper reports cleanup safely.
		if closeErr := client.close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	return loadFrom(client, options...)
}

func loadFrom(client configGetter, options ...LoadOption) error {
	for _, opt := range options {
		if opt.Group == "" {
			return fmt.Errorf("nacos group must not be empty")
		}
		if opt.DataId == "" {
			return fmt.Errorf("nacos data ID must not be empty")
		}
		// SDK cache filenames concatenate Data ID/group/namespace literally.
		// Reject separators before even checking a local failover filename,
		// so the private cache root cannot be escaped by a malformed ID.
		if !safeCacheComponent(opt.DataId) || !safeCacheComponent(opt.Group) {
			return errors.New("Nacos data ID/group contains an unsafe cache path character (details omitted)")
		}
		if opt.Target == nil {
			return fmt.Errorf("target for data ID %q must not be nil", opt.DataId)
		}
		content, err := client.GetConfig(vo.ConfigParam{DataId: opt.DataId, Group: opt.Group})
		if err != nil {
			// SDK errors may include URLs, response text, config bodies or
			// credentials. Report a fixed category, never wrap the original.
			category := "remote request failed (details omitted)"
			var netErr net.Error
			switch {
			case errors.Is(err, context.Canceled):
				category = "remote request canceled"
			case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
				category = "remote request timed out"
			}
			return fmt.Errorf("load data ID %q failed: %s", opt.DataId, category)
		}
		if err := unmarshalConfig(content, opt.Target); err != nil {
			// unmarshalConfig already strips source values and parser errors.
			return fmt.Errorf("decode data ID %q failed: %w", opt.DataId, err)
		}
	}
	return nil
}

// Configuration documents must be non-empty YAML mappings. The existing
// sigs.k8s.io/yaml binding preserves explicit zero/false and overlay semantics.
func unmarshalConfig(content string, target any) error {
	var fields map[string]any
	if err := yaml.Unmarshal([]byte(content), &fields); err != nil {
		return errors.New("expected a YAML mapping (details omitted)")
	}
	if len(fields) == 0 {
		return errors.New("configuration is empty")
	}
	if err := yaml.Unmarshal([]byte(content), target); err != nil {
		if field := safeTypeField(err, target); field != "" {
			return fmt.Errorf("field %s has an incompatible type (value omitted)", field)
		}
		return errors.New("configuration contains invalid field types or structure (details omitted)")
	}
	return nil
}

// sigs.k8s.io/yaml v1.3.0 formats the JSON error without %w. Only recover a
// field path from the exact JSON type-error wrapper and only if every path
// component belongs to the target's known Go schema. Never print raw text.
func safeTypeField(err error, target any) string {
	var field string
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field = typeErr.Field
	} else {
		const prefix = "error unmarshaling JSON: while decoding JSON: json: cannot unmarshal "
		message := err.Error()
		if !strings.HasPrefix(message, prefix) {
			return ""
		}
		_, tail, ok := strings.Cut(message, " into Go struct field ")
		if !ok {
			return ""
		}
		name, _, ok := strings.Cut(tail, " of type ")
		if !ok {
			return ""
		}
		_, field, ok = strings.Cut(name, ".") // discard JSON decoder's struct name
		if !ok {
			return ""
		}
	}
	schema := reflect.TypeOf(target)
	for _, part := range strings.Split(field, ".") {
		if schema == nil {
			return ""
		}
		for schema.Kind() == reflect.Ptr || schema.Kind() == reflect.Slice || schema.Kind() == reflect.Array {
			schema = schema.Elem()
		}
		if schema.Kind() != reflect.Struct {
			return ""
		}
		member, ok := schema.FieldByName(part)
		if !ok || !member.IsExported() {
			return ""
		}
		schema = member.Type
	}
	return field
}

// LoadService loads the service-owned configuration followed by the shared
// infrastructure configuration. Loading infra last makes it the authoritative
// source during a gradual migration from duplicated service fields.
func LoadService(dataID string, serviceTarget any, infraTarget ...any) error {
	return loadService(dataID, serviceTarget, Load, infraTarget...)
}

func loadService(dataID string, serviceTarget any, load func(...LoadOption) error, infraTarget ...any) error {
	if len(infraTarget) > 1 {
		return fmt.Errorf("service %s accepts at most one infra target", dataID)
	}

	options := []LoadOption{Service(dataID, serviceTarget)}
	if len(infraTarget) == 1 {
		options = append(options, Infra(infraTarget[0]))
	}

	if err := load(options...); err != nil {
		return fmt.Errorf("service %q: %w", dataID, err)
	}

	if applier, ok := serviceTarget.(interface{ ApplyInfra() }); ok {
		applier.ApplyInfra()
	}
	// Only the effective configuration can be validated. In particular etcd
	// connection fields come from infra, and service middleware true/false
	// values may be overlaid before Gateway applies its exceptions.
	if validator, ok := serviceTarget.(interface {
		ValidateStartup(*configvalidate.Validator)
	}); ok {
		infraDataID := ""
		if len(options) == 2 {
			infraDataID = options[1].DataId
		}
		v := configvalidate.New(dataID, infraDataID)
		validator.ValidateStartup(v)
		return v.Err()
	}
	return nil
}

// StartupConfig is required at production entrypoints, so adding a service
// without its dependency validation is a compile-time error. Load remains
// available for tools that read only a document (e.g. email migration).
type StartupConfig interface {
	ApplyInfra()
	ValidateStartup(*configvalidate.Validator)
}

func MustLoadService(dataID string, serviceTarget StartupConfig, infraTarget ...any) {
	if err := LoadService(dataID, serviceTarget, infraTarget...); err != nil {
		panic(err)
	}
}

func safeCacheComponent(value string) bool {
	return !strings.ContainsAny(value, "/\\\x00\r\n")
}

func valueOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}

	return fallback
}

func MustLoad(options ...LoadOption) {
	if err := Load(options...); err != nil {
		panic(err)
	}
}
