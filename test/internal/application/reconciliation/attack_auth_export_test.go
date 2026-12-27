package reconciliation_test

import (
	"context"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// Validación defensiva local/demo de exportación cross-tenant: aunque la
// fuente devolviera registros de otra empresa, no salen en la exportación;
// sin empresa del token no se exporta nada. Solo fixtures.

func TestAttackExportNoFiltraOtraEmpresa(t *testing.T) {
	propio := exportDoc()
	propio.TenantID, propio.Folio, propio.BatchID = "t1", "PROPIO-1", "b"
	ajeno := exportDoc()
	ajeno.TenantID, ajeno.Folio, ajeno.BatchID, ajeno.UUID = "t2", "AJENO-9", "b", "uuid-ajeno"
	svc := appreconciliation.ExportService{Repo: polizaRepo{docs: []rec.Document{propio, ajeno}}}

	_, rows, err := svc.Rows(context.Background(), "t1", "b", "accounting")
	if err != nil {
		t.Fatal(err)
	}
	joined := ""
	for _, r := range rows {
		joined += strings.Join(r, "|") + "\n"
	}
	if strings.Contains(joined, "AJENO-9") || strings.Contains(joined, "uuid-ajeno") {
		t.Fatalf("la exportación filtró otra empresa:\n%s", joined)
	}
	if _, _, err := svc.Rows(context.Background(), "", "b", "accounting"); err == nil {
		t.Fatal("exportar sin empresa del token debe fallar cerrado")
	}
	if _, _, err := svc.PolizaRows(context.Background(), "", "b", "poliza-contpaqi", "", ""); err == nil {
		t.Fatal("póliza sin empresa del token debe fallar cerrada")
	}
	if _, _, err := svc.Rows(context.Background(), "t1", "lote-de-otra-empresa", "accounting"); err == nil {
		// Sin error es aceptable solo si no trae datos: se revisa abajo.
		_, rows, _ := svc.Rows(context.Background(), "t1", "lote-de-otra-empresa", "accounting")
		for _, r := range rows {
			if strings.Contains(strings.Join(r, "|"), "PROPIO-1") {
				t.Fatalf("pedir otro lote no debe traer comprobantes de este lote: %v", rows)
			}
		}
	}
}
