package reconciliation_test

import (
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
)

func TestMagicMatches(t *testing.T) {
	if appreconciliation.MagicMatches(".jpg", []byte("<html>evil</html>")) {
		t.Fatal("HTML renombrado a jpg no debe pasar")
	}
	if !appreconciliation.MagicMatches(".jpg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2}) {
		t.Fatal("JPEG real rechazado")
	}
	if !appreconciliation.MagicMatches(".pdf", []byte("%PDF-1.7 resto")) {
		t.Fatal("PDF real rechazado")
	}
	if appreconciliation.MagicMatches(".pdf", []byte("MZ ejecutable")) {
		t.Fatal("ejecutable renombrado a pdf no debe pasar")
	}
	heic := append([]byte{0, 0, 0, 24}, []byte("ftypheic")...)
	if !appreconciliation.MagicMatches(".heic", heic) {
		t.Fatal("HEIC real rechazado")
	}
}

func TestCSVFormulaInjection(t *testing.T) {
	out := string(appreconciliation.RenderCSV([][]string{{"=2+5", "-123.45", "-cmd|' /C calc'!A0", "@SUM(A1:A9)", "normal"}}))
	if !strings.Contains(out, "'=2+5") || !strings.Contains(out, "'@SUM") {
		t.Fatalf("fórmula no neutralizada: %s", out)
	}
	if strings.Contains(out, "'-123.45") {
		t.Fatalf("monto negativo válido alterado: %s", out)
	}
	if !strings.Contains(out, "'-cmd") {
		t.Fatalf("fórmula con guion no neutralizada: %s", out)
	}
}
