package reconciliation_test

import (
	"strings"
	"testing"

	"expense-reconciler-go/internal/domain/reconciliation"
)

func TestSampleDeterministic(t *testing.T) {
	if !reconciliation.SampleRequired("0000" + strings.Repeat("ab", 30)) {
		t.Fatal("hash 0 debe caer en muestra")
	}
	if reconciliation.SampleRequired("0001" + strings.Repeat("ab", 30)) {
		t.Fatal("hash 1 no debe caer")
	}
	if reconciliation.SampleRequired("zz") {
		t.Fatal("hash inválido no cae")
	}
}
func TestWilsonNoEvidence(t *testing.T) {
	lo, hi := reconciliation.WilsonInterval(0, 0)
	if lo != 0 || hi != 1 {
		t.Fatalf("sin evidencia [0,1], fue [%v,%v]", lo, hi)
	}
	lo, hi = reconciliation.WilsonInterval(19, 20)
	if lo <= 0 || hi > 1 || lo >= hi {
		t.Fatalf("intervalo inválido [%v,%v]", lo, hi)
	}
}
func TestOrigin(t *testing.T) {
	if reconciliation.OriginOf("ticket", "image/heic") != "foto" || reconciliation.OriginOf("factura", "application/pdf") != "pdf" || reconciliation.OriginOf("cfdi", "text/xml") != "cfdi" {
		t.Fatal("origen mal clasificado")
	}
}
