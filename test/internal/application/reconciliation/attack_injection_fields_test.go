package reconciliation_test

import (
	"strings"
	"testing"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// Medio: descripción/referencia enormes con CRLF en CSV bancario quedan
// limpias y acotadas (el PDF ya acotaba; el CSV no).
func TestAttackInjectionBankCSVCamposAcotados(t *testing.T) {
	csv := "fecha,descripcion,referencia,cargo\n2026-12-01,\"Pago\r\nlinea forjada " + strings.Repeat("x", 5000) + "\",\"" + strings.Repeat("r", 5000) + "\",100.00\n"
	txns, errs, err := apprec.ParseBankCSV([]byte(csv))
	if err != nil || len(errs) > 0 || len(txns) != 1 {
		t.Fatalf("txns=%v errs=%v err=%v", txns, errs, err)
	}
	if len([]rune(txns[0].Description)) > 500 || len([]rune(txns[0].Reference)) > 200 {
		t.Fatalf("sin tope: desc=%d ref=%d", len([]rune(txns[0].Description)), len([]rune(txns[0].Reference)))
	}
	if strings.ContainsAny(txns[0].Description+txns[0].Reference, "\r\n") {
		t.Fatalf("CRLF en movimiento: %+v", txns[0])
	}
}

// Fuerte XXE / anidamiento: DOCTYPE con entidad externa y XML muy
// anidado se rechazan sin leer archivos ni agotar memoria.
func TestAttackInjectionCFDIxxeYAnidamiento(t *testing.T) {
	xxe := `<?xml version="1.0"?><!DOCTYPE c [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><cfdi:Comprobante Version="4.0"/>`
	if _, err := apprec.ParseCFDI([]byte(xxe)); err == nil {
		t.Fatal("XXE debió rechazarse")
	}
	deep := strings.Repeat("<a>", 500) + strings.Repeat("</a>", 500)
	if _, err := apprec.ParseCFDI([]byte(deep)); err == nil {
		t.Fatal("anidamiento excesivo debió rechazarse")
	}
}

// Segundo orden: campos manuales enormes/con controles se limpian y
// acotan al validar; la fórmula CSV tras ancho cero se neutraliza.
func TestAttackInjectionCamposManualesYFormulaCSV(t *testing.T) {
	d := &rec.Document{
		IssuerName:  "Café\r\nforjado " + strings.Repeat("e", 5000),
		Folio:       strings.Repeat("f", 5000),
		Description: strings.Repeat("d", 5000),
		Currency:    "MXN",
	}
	if err := apprec.ValidateDocumentFields(d); err != nil {
		t.Fatal(err)
	}
	if len([]rune(d.IssuerName)) > 200 || len([]rune(d.Folio)) > 64 || len([]rune(d.Description)) > 1000 {
		t.Fatalf("sin tope: %+v", d)
	}
	if strings.ContainsAny(d.IssuerName, "\r\n") {
		t.Fatalf("CRLF en emisor: %q", d.IssuerName)
	}
	out := string(apprec.RenderCSV([][]string{{"\u200b=cmd|' /C calc'!A0", "\ufeff@SUM(1+1)", "-2+3", "-123.45"}}))
	if !strings.Contains(out, "'\u200b=cmd") || !strings.Contains(out, "'\ufeff@SUM") || !strings.Contains(out, "'-2+3") {
		t.Fatalf("fórmula CSV no neutralizada: %q", out)
	}
	if strings.Contains(out, "'-123.45") {
		t.Fatalf("monto válido marcado como fórmula: %q", out)
	}
}
