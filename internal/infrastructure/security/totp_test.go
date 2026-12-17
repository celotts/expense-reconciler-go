package security

import (
	"testing"
	"time"
)

func TestTOTP(t *testing.T) {
	s := NewTOTPSecret()
	c, _ := TOTPCode(s, time.Now())
	if !ValidTOTP(s, c) {
		t.Fatal("código válido rechazado")
	}
	enc, _ := EncryptSecret("k", s)
	dec, _ := DecryptSecret("k", enc)
	if dec != s {
		t.Fatal("cifrado")
	}
}
