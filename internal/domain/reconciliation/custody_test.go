package reconciliation

import (
	"strings"
	"testing"
)

func TestSampleDeterministic(t *testing.T) {
	if !SampleRequired("0000" + strings.Repeat("ab", 30)) {
		t.Fatal("hash 0 debe caer en muestra")
	}
	if SampleRequired("0001" + strings.Repeat("ab", 30)) {
		t.Fatal("hash 1 no debe caer")
	}
	if SampleRequired("zz") {
		t.Fatal("hash inválido no cae")
	}
}
func TestWilsonNoEvidence(t *testing.T) {
	lo, hi := WilsonInterval(0, 0)
	if lo != 0 || hi != 1 {
		t.Fatalf("sin evidencia [0,1], fue [%v,%v]", lo, hi)
	}
	lo, hi = WilsonInterval(19, 20)
	if lo <= 0 || hi > 1 || lo >= hi {
		t.Fatalf("intervalo inválido [%v,%v]", lo, hi)
	}
}
func TestOrigin(t *testing.T) {
	if OriginOf("ticket", "image/heic") != "foto" || OriginOf("factura", "application/pdf") != "pdf" || OriginOf("cfdi", "text/xml") != "cfdi" {
		t.Fatal("origen mal clasificado")
	}
}
