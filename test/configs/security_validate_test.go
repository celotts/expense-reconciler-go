package configs_test

import (
	"testing"
	"time"

	"expense-reconciler-go/configs"
)

const p0StrongSecret = "0123456789abcdef0123456789abcdef"

func TestP0ValidateSSRFYTextoPlano(t *testing.T) {
	bad := []configs.Config{
		{JWTSecret: p0StrongSecret, SATURL: "https://169.254.169.254/latest"},
		{JWTSecret: p0StrongSecret, SATURL: "https://10.0.0.5/svc"},
		{JWTSecret: p0StrongSecret, SATURL: "https://user:pass@example.com/svc"},
		{JWTSecret: p0StrongSecret, OllamaURL: "http://ollama.example.com:11434"},
		{JWTSecret: p0StrongSecret, OllamaURL: "http://169.254.169.254"},
		{JWTSecret: p0StrongSecret, DatabaseURL: "postgres://u:p@db.example.com:5432/expense?sslmode=disable"},
		{JWTSecret: p0StrongSecret, AllowPublicRegister: true},
		{JWTSecret: p0StrongSecret, AccessTTL: 24 * time.Hour},
		{JWTSecret: p0StrongSecret, MFARequiredRoles: "admin,superusuario"},
		{JWTSecret: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	}
	for i, cfg := range bad {
		if cfg.Validate() == nil {
			t.Fatalf("caso %d debe rechazarse: %+v", i, cfg)
		}
	}
	good := []configs.Config{
		{AppEnv: "local", JWTSecret: configs.DefaultJWTSecret, SeedDemo: true, AllowPublicRegister: true,
			OllamaURL:   "http://host.docker.internal:11434",
			DatabaseURL: "postgres://expense:expense@postgres:5432/expense?sslmode=disable"},
		{JWTSecret: p0StrongSecret, OllamaURL: "off",
			SATURL:      "https://consultaqr.facturaelectronica.sat.gob.mx/ConsultaCFDIService.svc",
			DatabaseURL: "postgres://u:p@db.example.com:5432/expense?sslmode=verify-full"},
	}
	for i, cfg := range good {
		if err := cfg.Validate(); err != nil {
			t.Fatalf("caso bueno %d rechazado: %v", i, err)
		}
	}
}
