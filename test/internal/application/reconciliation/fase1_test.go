package reconciliation_test

import (
	"context"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/tenant"
)

type fakeTenants struct{ t *tenant.Tenant }

func (f fakeTenants) Create(context.Context, *tenant.Tenant) error { return nil }
func (f fakeTenants) GetByID(context.Context, string) (*tenant.Tenant, error) {
	return f.t, nil
}
func (f fakeTenants) GetByRFC(context.Context, string) (*tenant.Tenant, error) {
	return f.t, nil
}
func (f fakeTenants) Update(context.Context, *tenant.Tenant) error { return nil }

const cfdiPPD = `<?xml version="1.0"?>
<cfdi:Comprobante xmlns:cfdi="http://www.sat.gob.mx/cfd/4" Version="4.0" Serie="A" Folio="10" Fecha="2026-12-01T10:00:00" Sello="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" NoCertificado="00001000000500000001" Certificado="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" SubTotal="1000.00" Total="1060.00" Moneda="MXN" TipoDeComprobante="I" FormaPago="99" MetodoPago="PPD" LugarExpedicion="76000">
 <cfdi:Emisor Rfc="ABC010101AA1" Nombre="Proveedor" RegimenFiscal="601"/>
 <cfdi:Receptor Rfc="DEM010101AAA" Nombre="Empresa" DomicilioFiscalReceptor="76000" RegimenFiscalReceptor="601" UsoCFDI="G03"/>
 <cfdi:Conceptos><cfdi:Concepto ClaveProdServ="80101500" Cantidad="1" ClaveUnidad="E48" Descripcion="Honorarios" ValorUnitario="1000.00" Importe="1000.00">
   <cfdi:Impuestos><cfdi:Retenciones><cfdi:Retencion Impuesto="001" Importe="999.00"/></cfdi:Retenciones></cfdi:Impuestos>
 </cfdi:Concepto></cfdi:Conceptos>
 <cfdi:Impuestos TotalImpuestosTrasladados="160.00" TotalImpuestosRetenidos="100.00">
  <cfdi:Retenciones>
   <cfdi:Retencion Impuesto="001" Importe="100.00"/>
   <cfdi:Retencion Impuesto="002" Importe="0.00"/>
  </cfdi:Retenciones>
  <cfdi:Traslados><cfdi:Traslado Base="1000.00" Impuesto="002" TipoFactor="Tasa" TasaOCuota="0.160000" Importe="160.00"/></cfdi:Traslados>
 </cfdi:Impuestos>
 <cfdi:Complemento><tfd:TimbreFiscalDigital xmlns:tfd="http://www.sat.gob.mx/TimbreFiscalDigital" Version="1.1" UUID="12345678-1234-1234-1234-1234567890AB" FechaTimbrado="2026-12-01T10:01:00" RfcProvCertif="SAT970701NN3" SelloCFD="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" NoCertificadoSAT="00001000000500000002" SelloSAT="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"/></cfdi:Complemento>
</cfdi:Comprobante>`

func TestParseCFDIPPDYRetenciones(t *testing.T) {
	e, err := appreconciliation.ParseCFDI([]byte(cfdiPPD))
	if err != nil {
		t.Fatal(err)
	}
	if e.PaymentMethod != "PPD" || e.PaymentForm != "99" || e.CFDIUse != "G03" {
		t.Fatalf("pago/uso: %+v", e)
	}
	if e.RetentionISRCents != 10000 {
		t.Fatalf("retención ISR del total = %d, quiero 10000 (no la del concepto)", e.RetentionISRCents)
	}
	if e.TaxCents != 16000 || e.TotalCents != 106000 {
		t.Fatalf("impuestos/total: %+v", e)
	}
}

func TestFinalizeCFDIReceptorPPDDeducible(t *testing.T) {
	svc := appreconciliation.IngestionService{Tenants: fakeTenants{t: &tenant.Tenant{ID: "t1", RFC: "DEM010101AAA", ApprovalLimitCents: 500000}}}
	d := &rec.Document{TenantID: "t1", FundingSourceID: "f1", Kind: "cfdi", IssuerRFC: "ABC010101AA1", ReceiverRFC: "DEM010101AAA",
		UUID: "12345678-1234-1234-1234-1234567890AB", CFDIStatus: "vigente", CFDIType: "I", PaymentMethod: "PPD", IssuedAt: strptr("2026-12-01"), SubtotalCents: 100000, TaxCents: 16000, IVACents: 16000, RetentionISRCents: 10000, NonCreditableIVACents: 16000, TotalCents: 106000}
	if err := svc.Finalize(context.Background(), d, false, ""); err != nil {
		t.Fatal(err)
	}
	if d.Status != "validado" || !d.MissingComplement {
		t.Fatalf("PPD debe validar y marcar falta complemento: %+v", d)
	}
	// PPD sin REP: deducible, pero el IVA queda POR acreditar, no
	// acreditable, hasta ligarse el complemento de pago.
	if d.Deductible == nil || !*d.Deductible || d.CreditableIVACents != 0 || d.PendingCreditableIVACents != 16000 || d.NonCreditableIVACents != 0 {
		t.Fatalf("deducible/IVA por acreditar: %+v", d)
	}
	// Receptor distinto: revisión + no deducible
	d2 := &rec.Document{TenantID: "t1", FundingSourceID: "f1", Kind: "cfdi", IssuerRFC: "ABC010101AA1", ReceiverRFC: "XAXX010101000",
		UUID: "12345678-1234-1234-1234-1234567890AC", IssuedAt: strptr("2026-12-01"), SubtotalCents: 10000, TaxCents: 1600, TotalCents: 11600}
	_ = svc.Finalize(context.Background(), d2, false, "")
	if d2.Status != "requiere_revision" || d2.Deductible == nil || *d2.Deductible || !strings.Contains(d2.ReviewReason, "no es el de la empresa") {
		t.Fatalf("receptor distinto: %+v", d2)
	}
	// Ticket sin CFDI: no deducible, IVA no acreditable
	d3 := &rec.Document{TenantID: "t1", FundingSourceID: "f1", Kind: "ticket", IssuedAt: strptr("2026-12-01"), SubtotalCents: 10000, TaxCents: 1600, TotalCents: 11600}
	_ = svc.Finalize(context.Background(), d3, false, "")
	if d3.Deductible == nil || *d3.Deductible || d3.NonCreditableIVACents != 1600 || d3.CFDIStatus != "no_aplica" {
		t.Fatalf("ticket sin CFDI: %+v", d3)
	}
}

func TestAprobacionPoliticaYSinAutoaprobacion(t *testing.T) {
	svc := appreconciliation.IngestionService{Tenants: fakeTenants{t: &tenant.Tenant{ID: "t1", RFC: "DEM010101AAA", ApprovalLimitCents: 100000}}}
	d := &rec.Document{TenantID: "t1", FundingSourceID: "f1", Kind: "ticket", SubtotalCents: 200000, TotalCents: 200000}
	_ = svc.Finalize(context.Background(), d, false, "")
	if d.ApprovalStatus != "pendiente" || !d.RequiresApproval {
		t.Fatalf("arriba del límite debe quedar pendiente: %+v", d)
	}
	repo := &fakeRepo{doc: &rec.Document{ID: "d1", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", Kind: "ticket", TotalCents: 200000, Currency: "MXN", CreatedBy: "u1", ApprovalStatus: "pendiente", ResponsibleName: "Operador"}}
	svc2 := appreconciliation.IngestionService{Repo: repo}
	// Solo el administrador decide: contador/aprobador no, y nadie lo suyo.
	if _, err := svc2.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Contador", TenantID: "t1", Role: "contador"}, "d1", "aprobado", "Revisado"); err == nil {
		t.Fatal("contador no decide aprobaciones")
	}
	if _, err := svc2.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u1", Name: "Admin", TenantID: "t1", Role: "admin"}, "d1", "aprobado", "Revisado"); err == nil {
		t.Fatal("nadie debe aprobar lo suyo, ni el administrador")
	}
	got, err := svc2.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}, "d1", "rechazado", "")
	if err == nil || got != nil {
		t.Fatal("rechazo sin motivo debe fallar")
	}
	if _, err := svc2.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}, "d1", "aprobado", ""); err == nil {
		t.Fatal("aprobación sin motivo debe fallar")
	}
	got, err = svc2.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}, "d1", "aprobado", "Revisado")
	if err != nil || got.ApprovalStatus != "aprobado" || got.ApproverName != "Admin" || got.ApprovedAt == nil {
		t.Fatalf("aprobación: %+v err=%v", got, err)
	}
}

func TestCuadreBancarioFormalYCajaChica(t *testing.T) {
	stmt := int64(90000)
	b := &rec.Batch{ID: "b1", Folio: "LOT-1", OpeningBalanceCents: 100000, StatementBalanceCents: &stmt}
	f := &rec.FundingSource{Type: "caja_chica", FixedFundCents: 500000}
	docs := []rec.Document{
		{Status: "conciliado", TotalCents: 30000, ResponsibleName: "Ana"},
		{Status: "validado", TotalCents: 20000, ResponsibleName: "Ana"},
		{Status: "requiere_revision", TotalCents: 5000, ResponsibleName: "Luis"},
		{Status: "duplicado", TotalCents: 99900},
	}
	txns := []rec.BankTransaction{
		{Status: "conciliado", AmountCents: -30000},
		{Status: "sin_conciliar", AmountCents: 20000},
		{Status: "ignorado", AmountCents: -77700},
	}
	br := appreconciliation.ComputeBankReconciliation(b, f, docs, txns)
	if br.CalculatedBalanceCents != 90000 || br.BalanceDifferenceCents == nil || *br.BalanceDifferenceCents != 0 {
		t.Fatalf("cuadre saldo: %+v", br)
	}
	if br.TotalCargosCents != 30000 || br.TotalAbonosCents != 20000 {
		t.Fatalf("cargos/abonos: %+v", br)
	}
	if len(br.TransitTransactions) != 1 || len(br.TransitDocuments) != 2 {
		t.Fatalf("tránsito: %d/%d", len(br.TransitTransactions), len(br.TransitDocuments))
	}
	if br.ComprobadoCents != 50000 || br.PorComprobarCents != 5000 || br.PorReponerCents != 50000 {
		t.Fatalf("caja chica: comprobado %d por comprobar %d por reponer %d", br.ComprobadoCents, br.PorComprobarCents, br.PorReponerCents)
	}
	if br.DocumentsTotalCents != 50000 || br.DocumentsExcludedCents != 104900 {
		t.Fatalf("totales comprobantes %d excluidos %d", br.DocumentsTotalCents, br.DocumentsExcludedCents)
	}
	if len(br.PorResponsable) != 1 {
		t.Fatalf("por responsable: %+v", br.PorResponsable)
	}
}
