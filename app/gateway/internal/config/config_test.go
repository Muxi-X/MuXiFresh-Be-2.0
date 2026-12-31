package config

import (
	"testing"

	"sigs.k8s.io/yaml"
)

func TestApplyInfraPinsTransparencyMiddlewares(t *testing.T) {
	c := Config{}
	c.Infra.Middlewares.Timeout = true
	c.Infra.Middlewares.Gunzip = true
	c.Infra.Middlewares.Recover = true

	c.ApplyInfra()

	if c.RestConf.Middlewares.Timeout {
		t.Fatal("Timeout middleware must stay disabled for transparent proxying")
	}
	if c.RestConf.Middlewares.Gunzip {
		t.Fatal("Gunzip middleware must stay disabled for transparent proxying")
	}
	if !c.RestConf.Middlewares.Recover {
		t.Fatal("Recover middleware should be inherited from infra")
	}
}

func TestApplyInfraEnablesMaxBytesOnlyWithLimit(t *testing.T) {
	withLimit := Config{}
	withLimit.MaxBytes = 8 << 20
	withLimit.ApplyInfra()
	if !withLimit.Middlewares.MaxBytes {
		t.Fatal("MaxBytes middleware should be enabled when a positive limit is set")
	}

	withoutLimit := Config{}
	withoutLimit.Infra.Middlewares.MaxBytes = true
	withoutLimit.ApplyInfra()
	if withoutLimit.Middlewares.MaxBytes {
		t.Fatal("MaxBytes middleware should stay disabled when no positive limit is set")
	}
}

func TestGatewayYAMLTransparencyContract(t *testing.T) {
	const fixture = `Name: fixture-gateway
Host: 127.0.0.1
Port: 18080
Middlewares:
  Timeout: true
  Gunzip: true
  MaxBytes: false
  Recover: false
Upstreams:
  - Name: auth
    Host: fixture-auth.invalid
    Port: 18081
`
	const infraFixture = `Middlewares:
  Timeout: true
  Gunzip: true
  MaxBytes: true
  Recover: true
`

	for _, tt := range []struct {
		name        string
		maxBytes    string
		wantLimit   int64
		wantEnabled bool
	}{
		{"omitted", "", 0, false},
		{"zero", "MaxBytes: 0\n", 0, false},
		{"negative", "MaxBytes: -1\n", -1, false},
		{"positive", "MaxBytes: 1048576\n", 1048576, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var c Config
			if err := yaml.Unmarshal([]byte(fixture+tt.maxBytes), &c); err != nil {
				t.Fatal(err)
			}
			if err := yaml.Unmarshal([]byte(infraFixture), &c.Infra); err != nil {
				t.Fatal(err)
			}
			c.ApplyInfra()

			if c.MaxBytes != tt.wantLimit || c.Middlewares.MaxBytes != tt.wantEnabled {
				t.Fatal("gateway size middleware must depend only on a positive limit")
			}
			if c.Middlewares.Timeout || c.Middlewares.Gunzip || !c.Middlewares.Recover {
				t.Fatal("gateway transparency pins/inherited recovery changed")
			}
			if len(c.Upstreams) != 1 || c.Upstreams[0].Name != "auth" {
				t.Fatal("service-owned upstreams changed during infra injection")
			}
		})
	}
}
