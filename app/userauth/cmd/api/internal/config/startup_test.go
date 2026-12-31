package config

import (
	"MuXiFresh-Be-2.0/common/configvalidate"
	fixture "MuXiFresh-Be-2.0/common/configvalidate/testfixture"
	"MuXiFresh-Be-2.0/common/infra"
	"testing"
)

func TestStartupValidation(t *testing.T) {
	const id = "user-auth"
	valid := func() Config {
		c := Config{RestConf: fixture.REST(), Infra: fixture.Infra(), AccountCenterConf: fixture.RPCClient(),
			CaptchaConf: &CaptchaConf{Height: 40, Width: 100, Length: 4, ExpireTime: 5}, EmailCodeExpired: 10, TrustedProxyCIDRs: []string{"192.0.2.1, 2001:db8::/32"}}
		c.Infra.MongoDB = infra.MongoDBConf{} // auth API only talks to accountCenter, not MongoDB.
		c.JwtAuth.AccessSecret = fixture.Secret
		c.JwtAuth.AccessExpire = 3600
		c.JwtAuthChPass.AccessSecret = fixture.Secret
		c.JwtAuthChPass.AccessExpire = 300
		return c
	}
	c := valid()
	if err := fixture.Check(id, &c); err != nil {
		t.Fatal(err)
	}
	if c.EnforceSendCodeCaptcha || c.CaptchaConf.Maxskew != 0 || c.CaptchaConf.Dotcount != 0 || c.Infra.Redis.Tls || c.Infra.Redis.Pass != "" {
		t.Fatal("legal omitted/zero/false values changed")
	}
	c = valid()
	c.CaptchaConf = nil
	c.EmailCodeExpired = 0
	c.TrustedProxyCIDRs = nil
	c.JwtAuth.AccessExpire = 0
	c.JwtAuthChPass.AccessSecret = ""
	c.JwtAuthChPass.AccessExpire = 0
	c.AccountCenterConf.Etcd.Key = ""
	c.Infra.RpcAuth.Token = ""
	c.Infra.Redis.Type = ""
	c.Infra.SMTP.Password = ""
	c.Infra.ObjectStorage.SecretKey = ""
	fixture.ExpectFields(t, fixture.Check(id, &c),
		configvalidate.Problem{DataID: id, Field: "CaptchaConf"}, configvalidate.Problem{DataID: id, Field: "EmailCodeExpired"},
		configvalidate.Problem{DataID: id, Field: "TrustedProxyCIDRs"}, configvalidate.Problem{DataID: id, Field: "JwtAuth.AccessExpire"},
		configvalidate.Problem{DataID: id, Field: "JwtAuthChPass.AccessSecret"}, configvalidate.Problem{DataID: id, Field: "JwtAuthChPass.AccessExpire"},
		configvalidate.Problem{DataID: id, Field: "AccountCenterConf.Etcd.Key"}, configvalidate.Problem{DataID: "shared-test", Field: "RpcAuth.Token"},
		configvalidate.Problem{DataID: "shared-test", Field: "Redis.Type"}, configvalidate.Problem{DataID: "shared-test", Field: "SMTP.Password"},
		configvalidate.Problem{DataID: "shared-test", Field: "ObjectStorage.SecretKey"},
	)
	c = valid()
	c.CaptchaConf.Height = 0
	c.CaptchaConf.Width = 0
	c.CaptchaConf.Length = 0
	c.CaptchaConf.ExpireTime = 0
	c.CaptchaConf.Maxskew = -1
	c.CaptchaConf.Dotcount = -1
	c.TrustedProxyCIDRs = []string{"fixture-not-an-address"}
	fixture.ExpectFields(t, fixture.Check(id, &c),
		configvalidate.Problem{DataID: id, Field: "CaptchaConf.Height"}, configvalidate.Problem{DataID: id, Field: "CaptchaConf.Width"},
		configvalidate.Problem{DataID: id, Field: "CaptchaConf.Length"}, configvalidate.Problem{DataID: id, Field: "CaptchaConf.ExpireTime"},
		configvalidate.Problem{DataID: id, Field: "CaptchaConf.Maxskew"}, configvalidate.Problem{DataID: id, Field: "CaptchaConf.Dotcount"},
		configvalidate.Problem{DataID: id, Field: "TrustedProxyCIDRs"},
	)
}
