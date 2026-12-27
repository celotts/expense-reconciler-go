package reconciliation_test

import (
	"context"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
)

type polizaRepo struct {
	rec.Repository
	docs []rec.Document
}

func (r polizaRepo) ListDocuments(ctx context.Context, t, b, s, q string) ([]rec.Document, error) {
	return r.docs, nil
}
func TestPolizaCuadraYFaltantes(t *testing.T) {
	// La póliza solo incluye comprobantes que cuentan (validado/conciliado,
	// no rechazado, extemporáneo aprobado): el fixture debe ser válido.
	ded := true
	d := rec.Document{FileName: "f.xml", IssuerName: "Proveedor", UUID: "uuid-1", Status: "validado", CFDIStatus: "vigente", PaymentMethod: "PUE", SubtotalCents: 10000, TaxCents: 1600, IVACents: 1600, TotalCents: 11600, Deductible: &ded, AccountingAccount: "601-01-000", ApprovalStatus: "aprobado"}
	excluido := rec.Document{FileName: "dup.xml", IssuerName: "Proveedor", UUID: "uuid-2", Status: "duplicado", TotalCents: 11600, ApprovalStatus: "aprobado"}
	name, rows, err := appreconciliation.ExportService{Repo: polizaRepo{docs: []rec.Document{d, excluido}}}.PolizaRows(context.Background(), "t", "b", "poliza-contpaqi", "", "")
	if err != nil || name != "poliza-contpaqi" || len(rows) != 4 {
		t.Fatalf("%s %v %v", name, rows, err)
	}
	d.AccountingAccount = ""
	name, rows, _ = appreconciliation.ExportService{Repo: polizaRepo{docs: []rec.Document{d}}}.PolizaRows(context.Background(), "t", "b", "poliza-aspel", "", "")
	if name != "poliza-faltantes" || len(rows) != 2 {
		t.Fatalf("%s %v", name, rows)
	}
	_ = shared.Cents(0)
}
