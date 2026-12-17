package configs

import "testing"

func TestValidateProduction(t *testing.T) {
	bad := Config{JWTSecret: DefaultJWTSecret, ForceHTTPS: true}
	if bad.Validate() == nil {
		t.Fatal("secreto demo con HTTPS debe rechazarse")
	}
	bad2 := Config{JWTSecret: "0123456789abcdef0123456789abcdef", ForceHTTPS: true, SeedDemo: true}
	if bad2.Validate() == nil {
		t.Fatal("demo con HTTPS debe rechazarse")
	}
	ok := Config{JWTSecret: "0123456789abcdef0123456789abcdef", ForceHTTPS: true, SATURL: "https://example.com/svc"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("config válida rechazada: %v", err)
	}
	ssrf := Config{JWTSecret: "x", SATURL: "http://169.254.169.254/latest"}
	if ssrf.Validate() == nil {
		t.Fatal("SAT http no local debe rechazarse")
	}
}
