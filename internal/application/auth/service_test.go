package auth

import "testing"

func TestValidPassword(t *testing.T) {
	if ValidPassword("corta1!") || ValidPassword("sinmayuscula1!") || ValidPassword("SinNumero!!") {
		t.Fatal("contraseña débil aceptada")
	}
	if !ValidPassword("ClaveSegura2026!") {
		t.Fatal("contraseña fuerte rechazada")
	}
}
