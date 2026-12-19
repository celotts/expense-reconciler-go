package security_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	security "expense-reconciler-go/internal/infrastructure/security"
)

func TestJWTRejectsAlgNoneAndMissingClaims(t *testing.T) {
	m := security.JWTManager{Secret: []byte("secreto-de-prueba-0123456789abcdef"), TTL: time.Hour}
	tok, err := m.Issue(security.Claims{Subject: "u1", TenantID: "t1", Role: "admin", JTI: "j1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Parse(tok); err != nil {
		t.Fatalf("token válido rechazado: %v", err)
	}
	parts := strings.Split(tok, ".")
	noneHeader := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	if _, err := m.Parse(noneHeader + "." + parts[1] + "."); err == nil {
		t.Fatal("alg=none aceptado")
	}
	empty, _ := m.Issue(security.Claims{})
	if _, err := m.Parse(empty); err == nil {
		t.Fatal("token sin sub/tenant/jti aceptado")
	}
}

func TestTOTPCounter(t *testing.T) {
	secret := security.NewTOTPSecret()
	code, err := security.TOTPCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	counter, ok := security.ValidTOTPCounter(secret, code)
	if !ok || counter == 0 {
		t.Fatal("código válido rechazado")
	}
	if _, ok := security.ValidTOTPCounter(secret, "12345"); ok {
		t.Fatal("código corto aceptado")
	}
}
