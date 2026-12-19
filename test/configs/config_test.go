package configs_test

import (
	"testing"

	"expense-reconciler-go/configs"
)

func TestValidateProduction(t *testing.T) {
	bad := configs.Config{JWTSecret: configs.DefaultJWTSecret, ForceHTTPS: true}
	if bad.Validate() == nil {
		t.Fatal("secreto demo con HTTPS debe rechazarse")
	}
	bad2 := configs.Config{JWTSecret: "0123456789abcdef0123456789abcdef", ForceHTTPS: true, SeedDemo: true}
	if bad2.Validate() == nil {
		t.Fatal("demo con HTTPS debe rechazarse")
	}
	ok := configs.Config{JWTSecret: "0123456789abcdef0123456789abcdef", ForceHTTPS: true, SATURL: "https://example.com/svc"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("config válida rechazada: %v", err)
	}
	ssrf := configs.Config{AppEnv: "local", JWTSecret: "x", SATURL: "http://169.254.169.254/latest"}
	if ssrf.Validate() == nil {
		t.Fatal("SAT http no local debe rechazarse")
	}
}

func TestValidateSinAppEnvEsProduccion(t *testing.T) {
	// Detrás de proxy/LAN sin TLS propio: sin APP_ENV=local no arranca
	// con secreto conocido ni demo, aunque no haya ForceHTTPS.
	if (configs.Config{JWTSecret: configs.DefaultJWTSecret}).Validate() == nil {
		t.Fatal("secreto de desarrollo sin APP_ENV=local debe rechazarse")
	}
	strong := "0123456789abcdef0123456789abcdef"
	if (configs.Config{JWTSecret: strong, SeedDemo: true}).Validate() == nil {
		t.Fatal("demo sin APP_ENV=local debe rechazarse")
	}
	if err := (configs.Config{AppEnv: "local", JWTSecret: configs.DefaultJWTSecret, SeedDemo: true}).Validate(); err != nil {
		t.Fatalf("local explícito debe permitir desarrollo: %v", err)
	}
	if err := (configs.Config{JWTSecret: strong}).Validate(); err != nil {
		t.Fatalf("producción con secreto fuerte y sin demo debe pasar: %v", err)
	}
}
