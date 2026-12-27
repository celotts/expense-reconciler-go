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
	// ForceHTTPS sin certificado propio solo es válido detrás del proxy
	// HTTPS propio (TrustProxy); sin eso Validate rechaza el arranque.
	ok := configs.Config{JWTSecret: "0123456789abcdef0123456789abcdef", ForceHTTPS: true, TrustProxy: true, SATURL: "https://example.com/svc"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("config válida rechazada: %v", err)
	}
	// Negativo aislado: secreto fuerte pero ForceHTTPS sin certificado
	// ni proxy confiable redirigiría en círculo; debe rechazarse.
	if (configs.Config{JWTSecret: "0123456789abcdef0123456789abcdef", ForceHTTPS: true}).Validate() == nil {
		t.Fatal("ForceHTTPS sin certificado ni TrustProxy debe rechazarse")
	}
	// Con certificado propio no hace falta TrustProxy.
	if err := (configs.Config{JWTSecret: "0123456789abcdef0123456789abcdef", ForceHTTPS: true, TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"}).Validate(); err != nil {
		t.Fatalf("ForceHTTPS con certificado propio debe pasar: %v", err)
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

func TestDemoSoloLocalTest(t *testing.T) {
	strong := "0123456789abcdef0123456789abcdef"
	for _, env := range []string{"local", "test", " TEST ", "Local"} {
		cfg := configs.Config{AppEnv: env, JWTSecret: strong, SeedDemo: true}
		if !cfg.DemoAllowed() {
			t.Fatalf("demo debe permitirse en %q", env)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("demo en %q con secreto fuerte debe pasar: %v", env, err)
		}
	}
	for _, env := range []string{"", "production", "staging", "dev", "testing"} {
		cfg := configs.Config{AppEnv: env, JWTSecret: strong, SeedDemo: true}
		if cfg.DemoAllowed() || cfg.Validate() == nil {
			t.Fatalf("demo debe bloquearse en %q", env)
		}
	}
	// Test permite demo, pero no el secreto conocido de desarrollo:
	// con él se podría falsificar un token de cualquier empresa.
	if (configs.Config{AppEnv: "test", JWTSecret: configs.DefaultJWTSecret, SeedDemo: true}).Validate() == nil {
		t.Fatal("test con secreto de desarrollo debe rechazarse")
	}
}
