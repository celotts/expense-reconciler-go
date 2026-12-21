package auth_test

import (
	"testing"

	"expense-reconciler-go/internal/application/auth"
)

func TestValidPassword(t *testing.T) {
	if auth.ValidPassword("corta1!") || auth.ValidPassword("sinmayuscula1!") || auth.ValidPassword("SinNumero!!") {
		t.Fatal("contraseña débil aceptada")
	}
	if !auth.ValidPassword("ClaveSegura2026!") {
		t.Fatal("contraseña fuerte rechazada")
	}
}
