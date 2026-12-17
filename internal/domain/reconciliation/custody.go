package reconciliation

import (
	"encoding/hex"
	"math"
)

// SampleRequired: muestra determinista del 5% decidida por hash de contenido.
// El mismo archivo siempre cae o no cae en la muestra; nadie la elige a mano.
func SampleRequired(sha256hex string) bool {
	b, err := hex.DecodeString(sha256hex)
	if err != nil || len(b) < 2 {
		return false
	}
	v := int(b[0])<<8 | int(b[1])
	return v%20 == 0
}

// WilsonInterval: intervalo de confianza 95% para una proporción.
// Sin evidencia (n=0) devuelve [0,1]: no se afirma exactitud alguna.
func WilsonInterval(successes, n int) (float64, float64) {
	if n <= 0 {
		return 0, 1
	}
	const z = 1.96
	p := float64(successes) / float64(n)
	d := 1 + z*z/float64(n)
	c := p + z*z/(2*float64(n))
	m := z * math.Sqrt(p*(1-p)/float64(n)+z*z/(4*float64(n)*float64(n)))
	lo, hi := (c-m)/d, (c+m)/d
	if lo < 0 {
		lo = 0
	}
	if hi > 1 {
		hi = 1
	}
	return lo, hi
}

// OriginOf clasifica el origen de la lectura para la cadena de custodia.
func OriginOf(kind, mime string) string {
	if kind == "cfdi" {
		return "cfdi"
	}
	if len(mime) >= 6 && mime[:6] == "image/" {
		return "foto"
	}
	if mime == "application/pdf" {
		return "pdf"
	}
	if kind == "manual" {
		return "manual"
	}
	return "foto"
}
