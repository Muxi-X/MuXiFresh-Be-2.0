package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	fixture "MuXiFresh-Be-2.0/common/configvalidate/testfixture"
	"MuXiFresh-Be-2.0/common/infra"
	"testing"
)

func TestStartupValidation(t *testing.T) {
	const id = "gateway"
	c := Config{RestConf: fixture.REST(), Infra: infra.Config{Middlewares: infra.MiddlewaresConf{Timeout: true, Gunzip: true, MaxBytes: true}}, Upstreams: []Upstream{
		{Name: "auth", Host: "fixture-auth.invalid", Port: 18081}, {Name: "user", Host: "fixture-user.invalid", Port: 18082}, {Name: "task", Host: "fixture-task.invalid", Port: 18083},
		{Name: "review", Host: "fixture-review.invalid", Port: 18084}, {Name: "form", Host: "fixture-form.invalid", Port: 18085}, {Name: "schedule", Host: "::1", Port: 18086},
	}}
	// Gateway needs no shared MongoDB/Redis/Etcd/RpcAuth/SMTP. Its disabled
	// timeout/gunzip/max-bytes exceptions survive startup validation.
	if err := fixture.Check(id, &c); err != nil {
		t.Fatal(err)
	}
	if c.Middlewares.Timeout || c.Middlewares.Gunzip || c.Middlewares.MaxBytes {
		t.Fatal("gateway transparency changed")
	}
	for _, host := range []string{"backend_internal.lan.", "::1"} {
		c.Upstreams[0].Host = host
		if err := fixture.Check(id, &c); err != nil {
			t.Fatal(err)
		}
	}
	for _, host := range []string{"backend:8080", ":80", "bad host", "host/path", "http://host"} {
		c.Upstreams[0].Host = host
		fixture.ExpectFields(t, fixture.Check(id, &c), configvalidate.Problem{DataID: id, Field: "Upstreams[0].Host"})
	}
	c.Upstreams[0].Host = ""
	c.Upstreams[1].Name = "auth"
	c.Upstreams[2].Port = 0
	fixture.ExpectFields(t, fixture.Check(id, &c),
		configvalidate.Problem{DataID: id, Field: "Upstreams[0].Host"},
		configvalidate.Problem{DataID: id, Field: "Upstreams[1].Name"},
		configvalidate.Problem{DataID: id, Field: "Upstreams[2].Port"},
		configvalidate.Problem{DataID: id, Field: "Upstreams"},
	)
}
