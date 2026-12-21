package security_test

import (
	"testing"
	"time"

	security "expense-reconciler-go/internal/infrastructure/security"
)

func TestTOTP(t *testing.T) {
	s := security.NewTOTPSecret()
	c, _ := security.TOTPCode(s, time.Now())
	if !security.ValidTOTP(s, c) {
		t.Fatal("código válido rechazado")
	}
	enc, _ := security.EncryptSecret("k", s)
	dec, _ := security.DecryptSecret("k", enc)
	if dec != s {
		t.Fatal("cifrado")
	}
}
