package reconciliation_test

import (
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// El total de comprobantes solo suma lo que cuenta: validado/conciliado,
// no rechazado, y extemporáneo solo si ya fue aprobado.
func TestDocumentsTotalSoloLoQueCuenta(t *testing.T) {
	b := &rec.Batch{ID: "b1", Folio: "LOT-1", OpeningBalanceCents: 100000}
	f := &rec.FundingSource{Type: "banco"}
	docs := []rec.Document{
		{Status: "conciliado", ApprovalStatus: "aprobado", TotalCents: 10000, MatchedCents: 10000},   // suma; asignación N-a-1 completa
		{Status: "validado", ApprovalStatus: "aprobado", TotalCents: 20000},                          // suma
		{Status: "validado", ApprovalStatus: "pendiente", TotalCents: 30000},                         // suma: pendiente por monto, ya validado
		{Status: "validado", ApprovalStatus: "aprobado", Extemporaneous: true, TotalCents: 40000},    // suma: extemp. aprobado
		{Status: "duplicado", ApprovalStatus: "aprobado", TotalCents: 99900},                         // no
		{Status: "validado", ApprovalStatus: "rechazado", TotalCents: 50000},                         // no
		{Status: "conciliado", ApprovalStatus: "rechazado", TotalCents: 60000, MatchedCents: 60000},  // no, ni en conciliado ni su asignación
		{Status: "requiere_revision", ApprovalStatus: "pendiente", TotalCents: 70000},                // no
		{Status: "pendiente", ApprovalStatus: "pendiente", TotalCents: 80000},                        // no
		{Status: "validado", ApprovalStatus: "pendiente", Extemporaneous: true, TotalCents: 90000},   // no: extemp. pendiente
		{Status: "validado", ApprovalStatus: "aprobado", CFDIStatus: "cancelado", TotalCents: 11000}, // no: CFDI cancelado
		{Status: "conciliado", ApprovalStatus: "aprobado", CFDIType: "P", TotalCents: 12000},         // no: REP no es gasto
	}
	br := appreconciliation.ComputeBankReconciliation(b, f, docs, nil)
	if br.DocumentsTotalCents != 100000 {
		t.Fatalf("DocumentsTotalCents=%d, esperado 100000", br.DocumentsTotalCents)
	}
	if br.MatchedTotalCents != 10000 {
		t.Fatalf("MatchedTotalCents=%d, esperado 10000 (el conciliado rechazado no cuenta)", br.MatchedTotalCents)
	}
	if br.DocumentsExcludedCents != 99900+50000+60000+70000+80000+90000+11000+12000 {
		t.Fatalf("DocumentsExcludedCents=%d", br.DocumentsExcludedCents)
	}
	if br.PorComprobarCents != 70000+80000 {
		t.Fatalf("PorComprobarCents=%d, esperado 150000 (solo revisión/pendiente)", br.PorComprobarCents)
	}
}

// Por reponer restaura el fondo: es el comprobado, no fondo−comprobado
// (eso último es el efectivo que debería quedar en caja).
func TestCajaChicaPorReponerEsComprobado(t *testing.T) {
	b := &rec.Batch{ID: "b1", Folio: "LOT-1"}
	f := &rec.FundingSource{Type: "caja_chica", FixedFundCents: 500000}
	docs := []rec.Document{
		{Status: "validado", ApprovalStatus: "aprobado", TotalCents: 35000},
		{Status: "validado", ApprovalStatus: "aprobado", TotalCents: 12000},
		{Status: "requiere_revision", ApprovalStatus: "pendiente", TotalCents: 20000}, // vale por comprobar
		{Status: "duplicado", ApprovalStatus: "aprobado", TotalCents: 35000},
	}
	br := appreconciliation.ComputeBankReconciliation(b, f, docs, nil)
	if br.ComprobadoCents != 47000 || br.PorReponerCents != 47000 {
		t.Fatalf("comprobado=%d porReponer=%d, esperado 47000/47000", br.ComprobadoCents, br.PorReponerCents)
	}
	if br.PorComprobarCents != 20000 {
		t.Fatalf("PorComprobarCents=%d, esperado 20000", br.PorComprobarCents)
	}
}
