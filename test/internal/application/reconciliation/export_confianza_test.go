package reconciliation_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
)

func exportBool(v bool) *bool { return &v }

func exportDoc() rec.Document {
	return rec.Document{
		FileName: "f.xml", IssuerName: "Proveedor", Folio: "A1", UUID: "uuid-1",
		Kind: "cfdi", CFDIStatus: "vigente", PaymentMethod: "PUE",
		Status: "validado", ApprovalStatus: "aprobado", AccountingAccount: "601-01-000",
		SubtotalCents: 10000, IVACents: 1600, IEPSCents: 800, TaxCents: 2400,
		TotalCents: 12400, Deductible: exportBool(true), CreditableIVACents: 99999,
	}
}

func rowsContain(rows [][]string, needle string) bool {
	for _, r := range rows {
		if strings.Contains(strings.Join(r, "|"), needle) {
			return true
		}
	}
	return false
}

// Exportación contable: solo que cuentan en datos/totales, cancelado y
// duplicado en manifiesto con motivo, IVA/IEPS separados y acreditable
// recalculado en servidor (99999 del fixture se ignora).
func TestExportAccountingSoloQueCuentanConManifiesto(t *testing.T) {
	ok := exportDoc()
	cancelled := exportDoc()
	cancelled.UUID, cancelled.CFDIStatus, cancelled.Status = "uuid-2", "cancelado", "conciliado"
	dup := exportDoc()
	dup.UUID, dup.Status = "uuid-3", "duplicado"
	svc := appreconciliation.ExportService{Repo: polizaRepo{docs: []rec.Document{ok, cancelled, dup}}}
	name, rows, err := svc.Rows(context.Background(), "t", "b", "accounting")
	if err != nil || name != "clasificacion-contable" {
		t.Fatalf("%s %v", name, err)
	}
	// encabezado + 1 que cuenta + manifiesto/totales/2 excluidos/completitud
	if len(rows) != 7 {
		t.Fatalf("filas=%d: %v", len(rows), rows)
	}
	joined := ""
	for _, r := range rows {
		joined += strings.Join(r, "|") + "\n"
	}
	for _, want := range []string{"MANIFIESTO", "TOTALES QUE CUENTAN", "EXCLUIDO", "cancelado", "duplicado", "COMPLETITUD", "sin truncar"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("falta %q en:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "999.99") {
		t.Fatalf("acreditable del cliente se filtró:\n%s", joined)
	}
	data := strings.Join(rows[1], "|")
	if !strings.Contains(data, "16.00") || !strings.Contains(data, "8.00") || !strings.Contains(data, "124.00") {
		t.Fatalf("IVA/IEPS/total separados: %s", data)
	}
	// Manifiesto como descarga separada por la misma ruta Rows.
	name, rows, err = svc.Rows(context.Background(), "t", "b", "manifiesto")
	if err != nil || name != "manifiesto-exportacion" || !rowsContain(rows, "EXCLUIDO") || !rowsContain(rows, "cancelado") {
		t.Fatalf("manifiesto: %s err=%v filas=%v", name, err, rows)
	}
}

// Póliza: retenciones ISR/IVA separadas, abono al origen (caja, no banco),
// PPD sin REP a IVA por acreditar y cuadre cargo=abono.
func TestPolizaRetencionesOrigenYPPD(t *testing.T) {
	d := exportDoc()
	d.PaymentMethod = "PPD"
	d.FundingType = "caja_chica"
	d.RetentionISRCents, d.RetentionIVACents = 1000, 500
	d.TotalCents = 10000 + 2400 - 1500 // 10900
	svc := appreconciliation.ExportService{Repo: polizaRepo{docs: []rec.Document{d}}}
	name, rows, err := svc.PolizaRows(context.Background(), "t", "b", "poliza-aspel", "", "")
	if err != nil || name != "poliza-aspel" {
		t.Fatalf("%s %v %v", name, rows, err)
	}
	// gasto(100+8 IEPS) + IVA por acreditar 16 = cargos 124; caja 109 (Total neto) + ret ISR 10 + ret IVA 5 = abonos 124
	if len(rows) != 6 {
		t.Fatalf("filas=%d: %v", len(rows), rows)
	}
	for _, want := range []string{"IVA por acreditar (PPD sin REP)", "Retención ISR por enterar", "Retención IVA por enterar", "caja chica", "108.00", "16.00", "109.00"} {
		if !rowsContain(rows, want) {
			t.Fatalf("falta %q en %v", want, rows)
		}
	}
	if rowsContain(rows, "IVA acreditable Proveedor") {
		t.Fatalf("PPD sin REP no debe acreditar: %v", rows)
	}
}

// Cancelado fuera de póliza aunque esté conciliado; sin que cuenten,
// reporte de faltantes con el excluido y su motivo.
func TestPolizaCanceladoFuera(t *testing.T) {
	d := exportDoc()
	d.CFDIStatus, d.Status = "cancelado", "conciliado"
	svc := appreconciliation.ExportService{Repo: polizaRepo{docs: []rec.Document{d}}}
	name, rows, err := svc.PolizaRows(context.Background(), "t", "b", "poliza-contpaqi", "", "")
	if err != nil || name != "poliza-faltantes" || !rowsContain(rows, "Excluido") || !rowsContain(rows, "cancelado") {
		t.Fatalf("%s %v %v", name, rows, err)
	}
}

// XLSX: montos numéricos sumables, folio con ceros queda texto.
func TestRenderXLSXMontosNumericos(t *testing.T) {
	raw, err := appreconciliation.RenderXLSX("clasificacion-contable", [][]string{{"Folio", "Total"}, {"00123", "124.00"}, {"x", "-5.50"}})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var sheet string
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			sheet = string(b)
		}
	}
	if !strings.Contains(sheet, "<v>124.00</v>") || !strings.Contains(sheet, "<v>-5.50</v>") {
		t.Fatalf("montos no numéricos: %s", sheet)
	}
	if !strings.Contains(sheet, "00123") || strings.Contains(sheet, "<v>00123</v>") {
		t.Fatalf("folio debe quedar texto: %s", sheet)
	}
}
