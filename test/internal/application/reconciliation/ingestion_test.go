package reconciliation_test

import (
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
)

const sampleCFDI = `<?xml version="1.0" encoding="UTF-8"?>
<cfdi:Comprobante xmlns:cfdi="http://www.sat.gob.mx/cfd/4" xmlns:tfd="http://www.sat.gob.mx/TimbreFiscalDigital" Version="4.0" Serie="A" Folio="123" Fecha="2026-01-15T10:30:00" SubTotal="1000.00" Descuento="0.00" Moneda="MXN" Total="1160.00">
<cfdi:Emisor Rfc="ABC010101AA1" Nombre="Proveedor Demo SA de CV"/>
<cfdi:Receptor Rfc="DEM010101AAA" Nombre="Empresa Demo"/>
<cfdi:Conceptos><cfdi:Concepto Descripcion="Servicio de consultoría" Importe="1000.00"/></cfdi:Conceptos>
<cfdi:Impuestos TotalImpuestosTrasladados="160.00"/>
<cfdi:Complemento><tfd:TimbreFiscalDigital UUID="12345678-1234-1234-1234-1234567890AB"/></cfdi:Complemento>
</cfdi:Comprobante>`

func TestParseCFDI(t *testing.T) {
	e, err := appreconciliation.ParseCFDI([]byte(sampleCFDI))
	if err != nil {
		t.Fatal(err)
	}
	if e.IssuerRFC != "ABC010101AA1" || e.ReceiverRFC != "DEM010101AAA" || e.TotalCents != 116000 || e.TaxCents != 16000 || e.SubtotalCents != 100000 {
		t.Fatalf("%+v", e)
	}
	if e.UUID == "" || e.IssuedAt != "2026-01-15" || e.Folio != "A123" || !strings.Contains(e.Description, "consultoría") {
		t.Fatalf("%+v", e)
	}
	if _, err := appreconciliation.ParseCFDI([]byte("<xml/>")); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseBankCSV(t *testing.T) {
	csvData := "Fecha,Descripción,Referencia,Cargo,Abono,Saldo\n15/01/2026,PAGO PROVEEDOR,REF1,\"1,160.00\",,\"8,840.00\"\n2026-01-16,DEPOSITO,, ,5000.00,13840.00\nmal,PAGO,,10,,\n"
	txns, errs, err := appreconciliation.ParseBankCSV([]byte(csvData))
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 2 || len(errs) != 1 {
		t.Fatalf("txns=%d errs=%v", len(txns), errs)
	}
	if txns[0].AmountCents != -116000 || txns[0].TxnDate != "2026-01-15" || txns[1].AmountCents != 500000 {
		t.Fatalf("%+v", txns)
	}
	// monto firmado + separador ;
	txns2, _, err := appreconciliation.ParseBankCSV([]byte("fecha;concepto;monto\n01/02/2026;CARGO;-250.50\n"))
	if err != nil || len(txns2) != 1 || txns2[0].AmountCents != -25050 {
		t.Fatalf("%+v %v", txns2, err)
	}
}

func TestRenderXLSX(t *testing.T) {
	b, err := appreconciliation.RenderXLSX("conciliacion", [][]string{{"A", "B"}, {"1", "2"}})
	if err != nil || len(b) < 100 || b[0] != 'P' || b[1] != 'K' {
		t.Fatalf("xlsx inválido %v", err)
	}
}

func TestParseCFDIEstricto40(t *testing.T) {
	ieps := strings.Replace(sampleCFDI, `<cfdi:Impuestos TotalImpuestosTrasladados="160.00"/>`,
		`<cfdi:Impuestos TotalImpuestosTrasladados="999.00"><cfdi:Traslados><cfdi:Traslado Impuesto="002" Importe="100.00"/><cfdi:Traslado Impuesto="003" Importe="60.00"/></cfdi:Traslados></cfdi:Impuestos>`, 1)
	ieps = strings.Replace(ieps, `Nombre="Proveedor Demo SA de CV"/>`, `Nombre="Proveedor Demo SA de CV" RegimenFiscal="601"/>`, 1)
	e, err := appreconciliation.ParseCFDI([]byte(ieps))
	if err != nil {
		t.Fatal(err)
	}
	if e.IVACents != 10000 || e.IEPSCents != 6000 || e.TaxCents != 16000 || e.IssuerRegimen != "601" {
		t.Fatalf("IVA/IEPS/régimen: %+v", e)
	}
	if _, err := appreconciliation.ParseCFDI([]byte(strings.Replace(sampleCFDI, `Version="4.0"`, `Version="3.3"`, 1))); err == nil {
		t.Fatal("3.3 debe rechazarse como en cfdi_parser.py")
	}
	if _, err := appreconciliation.ParseCFDI([]byte(`<!DOCTYPE x [<!ENTITY e "x">]>` + sampleCFDI)); err == nil {
		t.Fatal("XXE debe rechazarse")
	}
}
