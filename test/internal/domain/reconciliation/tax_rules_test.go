package reconciliation_test

import (
	"testing"
	"time"

	"expense-reconciler-go/internal/domain/reconciliation"
)

func taxBool(v bool) *bool { return &v }

// El IVA acreditable lo calcula solo el servidor: lo que traiga el
// documento (cliente/IA/dato viejo) se ignora. IEPS nunca acredita.
func TestApplyServerTaxRulesIgnoraClienteYSeparaIEPS(t *testing.T) {
	d := reconciliation.Document{
		Kind: "cfdi", UUID: "U1", CFDIStatus: "vigente", PaymentMethod: "PUE",
		SubtotalCents: 10000, IVACents: 1600, IEPSCents: 800, TaxCents: 99999,
		Deductible: taxBool(true), CreditableIVACents: 99999, NonCreditableIVACents: 8888,
	}
	d.ApplyServerTaxRules()
	if d.TaxCents != 2400 || d.CreditableIVACents != 1600 || d.NonCreditableIVACents != 0 || d.PendingCreditableIVACents != 0 {
		t.Fatalf("desglose/acreditable: %+v", d)
	}
}

// PPD sin REP: por acreditar, no acreditado. Con REP: acredita.
func TestPPDSinREPQuedaPorAcreditar(t *testing.T) {
	d := reconciliation.Document{
		Kind: "cfdi", UUID: "U2", CFDIStatus: "vigente", PaymentMethod: "PPD",
		IVACents: 1600, Deductible: taxBool(true), CreditableIVACents: 1600,
	}
	d.ApplyServerTaxRules()
	if !d.MissingComplement || d.CreditableIVACents != 0 || d.PendingCreditableIVACents != 1600 || d.NonCreditableIVACents != 0 {
		t.Fatalf("PPD sin REP: %+v", d)
	}
	d.HasPaymentComplement = true
	d.ApplyServerTaxRules()
	if d.MissingComplement || d.CreditableIVACents != 1600 || d.PendingCreditableIVACents != 0 {
		t.Fatalf("PPD con REP: %+v", d)
	}
}

// Cancelado y no encontrado: nada acredita; no deducible tampoco.
func TestCanceladoNoAcreditaNiCuenta(t *testing.T) {
	for _, status := range []string{"cancelado", "no_encontrado"} {
		d := reconciliation.Document{
			Kind: "cfdi", UUID: "U3", CFDIStatus: status, PaymentMethod: "PUE",
			Status: "conciliado", ApprovalStatus: "aprobado", TotalCents: 11600,
			IVACents: 1600, Deductible: taxBool(true), CreditableIVACents: 1600,
		}
		d.ApplyServerTaxRules()
		if d.CreditableIVACents != 0 || d.PendingCreditableIVACents != 0 || d.NonCreditableIVACents != 1600 {
			t.Fatalf("%s acreditable: %+v", status, d)
		}
		if status == "cancelado" && (d.CountsInTotal() || d.ExclusionReason() == "") {
			t.Fatalf("cancelado no debe contar y debe explicar: %+v", d)
		}
	}
	ticket := reconciliation.Document{Kind: "ticket", CFDIStatus: "no_aplica", TaxCents: 1600, Deductible: taxBool(false)}
	ticket.ApplyServerTaxRules()
	if ticket.IVACents != 1600 || ticket.NonCreditableIVACents != 1600 || ticket.CreditableIVACents != 0 {
		t.Fatalf("legado tax=IVA no deducible: %+v", ticket)
	}
}

// Estados SAT persistibles: sin_verificar/no_encontrado se conservan,
// basura no se guarda cruda.
func TestNormalizeCFDIStatusPersistible(t *testing.T) {
	cases := map[string]string{
		"vigente": "vigente", " Cancelado ": "cancelado", "sin_verificar": "sin_verificar",
		"no_encontrado": "no_encontrado", "desconocido": "desconocido", "no_aplica": "no_aplica",
	}
	for in, want := range cases {
		if got := reconciliation.NormalizeCFDIStatus(in, "U"); got != want {
			t.Fatalf("NormalizeCFDIStatus(%q)=%q quiero %q", in, got, want)
		}
	}
	if got := reconciliation.NormalizeCFDIStatus("inventado", "U"); got != "sin_verificar" {
		t.Fatalf("basura con UUID=%q", got)
	}
	if got := reconciliation.NormalizeCFDIStatus("inventado", ""); got != "no_aplica" {
		t.Fatalf("basura sin UUID=%q", got)
	}
	if got := reconciliation.NormalizeCFDIStatus("", "U"); got != "" {
		t.Fatalf("vacío se respeta para defecto de ingestion: %q", got)
	}
}

func TestFindingsCanceladoNoEncontradoEImpuestos(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	base := findingsTestDoc("2026-12-10")
	base.CFDIStatus = "no_encontrado"
	codes := findingCodes(reconciliation.EvaluateFindings(base, findingsTestBatch(), now))
	if len(codes) != 1 || codes[0] != "CFDI_NO_ENCONTRADO" {
		t.Fatalf("no encontrado: %v", codes)
	}
	base = findingsTestDoc("2026-12-10")
	base.IVACents, base.IEPSCents, base.TaxCents = 1600, 800, 1600
	codes = findingCodes(reconciliation.EvaluateFindings(base, findingsTestBatch(), now))
	if len(codes) != 1 || codes[0] != "IMPUESTOS_NO_CUADRAN" {
		t.Fatalf("impuestos: %v", codes)
	}
}
