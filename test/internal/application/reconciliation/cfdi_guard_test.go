package reconciliation_test

import (
	"context"
	"strings"
	"testing"

	"expense-reconciler-go/internal/application/ports"
	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
)

// CFDI fabricado/incompleto: entra a revisión, nunca deducible.
func TestParseCFDIFabricadoSinSelloNiTipoQuedaEnRevision(t *testing.T) {
	xml := strings.Replace(sampleCFDI, ` TipoDeComprobante="I"`, "", 1)
	xml = strings.Replace(xml, `Sello="`+strings.Repeat("A", 80)+`"`, `Sello="x"`, 1)
	e, err := appreconciliation.ParseCFDI([]byte(xml))
	if err != nil {
		t.Fatal(err)
	}
	if !e.Pending || e.SealPresent || len(e.StructureIssues) == 0 {
		t.Fatalf("fabricado debe quedar pendiente con hallazgos: %+v", e)
	}
}

func TestParseCFDIUUIDFechaYMontoEstricto(t *testing.T) {
	for name, xml := range map[string]string{
		"uuid":   strings.Replace(sampleCFDI, "12345678-1234-1234-1234-1234567890AB", "NO-ES-UUID", 1),
		"fecha":  strings.Replace(sampleCFDI, "2026-01-15T10:30:00", "2026-02-30T10:30:00", 1),
		"monto":  strings.Replace(sampleCFDI, `Total="1160.00"`, `Total="1,160.00"`, 1),
		"cuadre": strings.Replace(sampleCFDI, `Total="1160.00"`, `Total="1161.00"`, 1),
	} {
		e, err := appreconciliation.ParseCFDI([]byte(xml))
		if err != nil || e == nil || !e.Pending {
			t.Fatalf("%s: err=%v e=%+v", name, err, e)
		}
	}
}

func TestParseCFDITiposEPNTNoSonGasto(t *testing.T) {
	rel := `<cfdi:CfdiRelacionados TipoRelacion="01"><cfdi:CfdiRelacionado UUID="AAAAAAAA-1234-1234-1234-1234567890AB"/></cfdi:CfdiRelacionados>`
	for _, tipo := range []string{"E", "N", "T"} {
		xml := strings.Replace(sampleCFDI, `TipoDeComprobante="I"`, `TipoDeComprobante="`+tipo+`"`, 1)
		xml = strings.Replace(xml, "<cfdi:Emisor", rel+"<cfdi:Emisor", 1)
		if tipo == "N" {
			xml = strings.Replace(xml, "</cfdi:Complemento>", `<nomina12:Nomina xmlns:nomina12="http://www.sat.gob.mx/nomina12" Version="1.2"/></cfdi:Complemento>`, 1)
		}
		if tipo == "T" {
			xml = strings.Replace(xml, "</cfdi:Complemento>", `<cartaporte31:CartaPorte xmlns:cartaporte31="http://www.sat.gob.mx/CartaPorte31" Version="3.1"/></cfdi:Complemento>`, 1)
		}
		e, err := appreconciliation.ParseCFDI([]byte(xml))
		if err != nil || !e.Pending || e.CFDIType != tipo || len(e.RelatedUUIDs) != 1 {
			t.Fatalf("tipo %s: err=%v e=%+v", tipo, err, e)
		}
	}
	// Pago REP: total cero, complemento Pagos y DoctoRelacionado.
	xml := strings.Replace(sampleCFDI, `TipoDeComprobante="I"`, `TipoDeComprobante="P"`, 1)
	xml = strings.Replace(xml, `SubTotal="1000.00"`, `SubTotal="0"`, 1)
	xml = strings.Replace(xml, `Total="1160.00"`, `Total="0"`, 1)
	xml = strings.Replace(xml, "</cfdi:Complemento>", `<pago20:Pagos xmlns:pago20="http://www.sat.gob.mx/Pagos20" Version="2.0"><pago20:Pago><pago20:DoctoRelacionado IdDocumento="AAAAAAAA-1234-1234-1234-1234567890AB"/></pago20:Pago></pago20:Pagos></cfdi:Complemento>`, 1)
	e, err := appreconciliation.ParseCFDI([]byte(xml))
	if err != nil || !e.Pending || e.CFDIType != "P" || len(e.RelatedUUIDs) != 1 {
		t.Fatalf("tipo P: err=%v e=%+v", err, e)
	}
}

func cfdiGuardDoc(status string) *rec.Document {
	return &rec.Document{TenantID: "t1", FundingSourceID: "f1", Kind: "cfdi", Origin: "cfdi",
		IssuerRFC: "ABC010101AA1", ReceiverRFC: "DEM010101AAA",
		UUID: "12345678-1234-1234-1234-1234567890AB", CFDIStatus: status,
		IssuedAt: strptr("2026-12-01"), SubtotalCents: 100000, TaxCents: 22000,
		NonCreditableIVACents: 16000, TotalCents: 122000}
}

func TestFinalizeCFDIEstadosSATDeducibleEIVA(t *testing.T) {
	svc := appreconciliation.IngestionService{Tenants: fakeTenants{t: &tenant.Tenant{ID: "t1", RFC: "DEM010101AAA", ApprovalLimitCents: 500000}}}
	// Sin verificar: gasto puede validar, pero no deducible ni IVA acreditable.
	d := cfdiGuardDoc("sin_verificar")
	if err := svc.Finalize(context.Background(), d, false, ""); err != nil {
		t.Fatal(err)
	}
	if d.Status != "validado" || d.Deductible == nil || *d.Deductible || d.CreditableIVACents != 0 || d.NonCreditableIVACents != 16000 {
		t.Fatalf("sin_verificar: %+v", d)
	}
	// Vigente: deducible y solo IVA (160), nunca Tax completo con IEPS (220).
	d = cfdiGuardDoc("vigente")
	_ = svc.Finalize(context.Background(), d, false, "")
	if d.Status != "validado" || d.Deductible == nil || !*d.Deductible || d.CreditableIVACents != 16000 || d.IVACents != 16000 || d.IEPSCents != 6000 {
		t.Fatalf("vigente: %+v", d)
	}
	// Cancelado y no encontrado: no suma (requiere_revision), no deducible.
	for _, st := range []string{"cancelado", "no_encontrado"} {
		d = cfdiGuardDoc(st)
		_ = svc.Finalize(context.Background(), d, false, "")
		if d.Status != "requiere_revision" || d.Deductible == nil || *d.Deductible || d.CreditableIVACents != 0 {
			t.Fatalf("%s: %+v", st, d)
		}
	}
	// PDF factura con UUID: revisión, no auto-valida.
	d = cfdiGuardDoc("sin_verificar")
	d.Kind, d.Origin, d.ExtractionStatus = "factura", "pdf", "completada"
	_ = svc.Finalize(context.Background(), d, true, "Factura PDF en revisión")
	if d.Status != "requiere_revision" || d.Deductible == nil || *d.Deductible {
		t.Fatalf("pdf factura: %+v", d)
	}
}

type cfdiGuardRepo struct {
	rec.Repository
	bySHA   *rec.Document
	byUUID  *rec.Document
	doc     *rec.Document
	docs    map[string]*rec.Document
	created int
}

func (r *cfdiGuardRepo) GetBatch(_ context.Context, tenantID, id string) (*rec.Batch, error) {
	return &rec.Batch{ID: id, TenantID: tenantID, Status: "abierto", PeriodYear: 2026, PeriodMonth: 12, FundingSourceID: "f1"}, nil
}
func (r *cfdiGuardRepo) GetFunding(_ context.Context, tenantID, id string) (*rec.FundingSource, error) {
	return &rec.FundingSource{ID: id, TenantID: tenantID, Name: "Banco", Type: "banco", Currency: "MXN", DisponibleCents: 10000000, Active: true}, nil
}
func (r *cfdiGuardRepo) FindBySHA256(_ context.Context, _, _ string) (*rec.Document, error) {
	if r.bySHA == nil {
		return nil, shared.ErrNotFound
	}
	cp := *r.bySHA
	return &cp, nil
}
func (r *cfdiGuardRepo) FindDuplicateContent(_ context.Context, d *rec.Document) (*rec.Document, error) {
	if r.byUUID == nil || !strings.EqualFold(r.byUUID.UUID, d.UUID) || r.byUUID.ID == d.ID {
		return nil, shared.ErrNotFound
	}
	cp := *r.byUUID
	return &cp, nil
}
func (r *cfdiGuardRepo) CreateDocument(_ context.Context, d *rec.Document) error {
	r.created++
	cp := *d
	r.doc = &cp
	if r.docs == nil {
		r.docs = map[string]*rec.Document{}
	}
	r.docs[d.ID] = &cp
	return nil
}
func (r *cfdiGuardRepo) GetDocument(_ context.Context, tenantID, id string) (*rec.Document, error) {
	if got, ok := r.docs[id]; ok && got.TenantID == tenantID {
		cp := *got
		return &cp, nil
	}
	if r.doc == nil || r.doc.TenantID != tenantID || r.doc.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *r.doc
	return &cp, nil
}
func (r *cfdiGuardRepo) UpdateDocument(_ context.Context, d *rec.Document) error {
	cp := *d
	r.doc = &cp
	if r.docs == nil {
		r.docs = map[string]*rec.Document{}
	}
	r.docs[d.ID] = &cp
	return nil
}

type cfdiGuardExtractor struct{ calls *int }

func (e cfdiGuardExtractor) Extract(_ context.Context, _, _ string, _ []byte) (*ports.Extracted, error) {
	*e.calls++
	return &ports.Extracted{Kind: "ticket", Pending: true, Reason: "no debe llamarse"}, nil
}

func TestUploadIdempotenteSHAyUUIDAntesDeOCR(t *testing.T) {
	existing := cfdiGuardDoc("sin_verificar")
	existing.ID, existing.BatchID, existing.Status = "doc-existente", "b1", "validado"
	calls := 0
	repo := &cfdiGuardRepo{bySHA: existing, byUUID: existing}
	svc := appreconciliation.IngestionService{Repo: repo, Storage: &fakeStorage{}, Extractor: cfdiGuardExtractor{calls: &calls}}
	actor := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Admin", Role: "admin"}
	// Mismo contenido (SHA): devuelve el existente sin OCR ni asiento.
	res, err := svc.Upload(context.Background(), actor, "b1", []appreconciliation.UploadFile{{Name: "ticket.jpg", Mime: "image/jpeg", Data: []byte{0xFF, 0xD8, 0xFF, 0x00}}})
	if err != nil || len(res) != 1 || res[0].Document == nil || res[0].Document.ID != "doc-existente" || calls != 0 || repo.created != 0 {
		t.Fatalf("sha idempotente: res=%+v err=%v calls=%d created=%d", res, err, calls, repo.created)
	}
	// Mismo UUID, otro SHA: tampoco crea asiento.
	repo.bySHA = nil
	res, err = svc.Upload(context.Background(), actor, "b1", []appreconciliation.UploadFile{{Name: "factura.xml", Mime: "application/xml", Data: []byte(sampleCFDI)}})
	if err != nil || len(res) != 1 || res[0].Document == nil || res[0].Document.ID != "doc-existente" || repo.created != 0 {
		t.Fatalf("uuid idempotente: res=%+v err=%v created=%d", res, err, repo.created)
	}
}

func TestVerifySATCambiaDeducibleYEstado(t *testing.T) {
	doc := cfdiGuardDoc("sin_verificar")
	doc.ID, doc.BatchID, doc.Status = "d1", "b1", "validado"
	repo := &cfdiGuardRepo{doc: doc}
	svc := appreconciliation.IngestionService{Repo: repo,
		Tenants:    fakeTenants{t: &tenant.Tenant{ID: "t1", RFC: "DEM010101AAA", ApprovalLimitCents: 500000}},
		SATEnabled: true,
		SATVerify: func(_ context.Context, _, _, _ string, _ int64) (string, string, error) {
			return "cancelado", "CFDI cancelado según consulta pública SAT.", nil
		}}
	actor := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Admin", Role: "admin"}
	got, err := svc.VerifySAT(context.Background(), actor, "d1")
	if err != nil || got.CFDIStatus != "cancelado" || got.Status != "requiere_revision" ||
		got.Deductible == nil || *got.Deductible || got.CreditableIVACents != 0 {
		t.Fatalf("cancelado: %+v err=%v", got, err)
	}
	svc.SATVerify = func(_ context.Context, _, _, _ string, _ int64) (string, string, error) {
		return "vigente", "CFDI vigente según consulta pública SAT.", nil
	}
	got, err = svc.VerifySAT(context.Background(), actor, "d1")
	if err != nil || got.CFDIStatus != "vigente" || got.Status != "validado" ||
		got.Deductible == nil || !*got.Deductible || got.CreditableIVACents != 16000 {
		t.Fatalf("vigente: %+v err=%v", got, err)
	}
}

// REP tipo P liga al PPD relacionado: el IVA por acreditar pasa a
// acreditable y queda guardado el UUID del complemento.
func TestREPLigaPPDYLiberaIVAPorAcreditar(t *testing.T) {
	deducible := true
	ppd := &rec.Document{ID: "ppd1", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", Kind: "cfdi", Origin: "cfdi",
		IssuerRFC: "ABC010101AA1", ReceiverRFC: "DEM010101AAA", UUID: "12345678-1234-1234-1234-1234567890AB",
		CFDIStatus: "vigente", CFDIType: "I", PaymentMethod: "PPD", MissingComplement: true, Status: "validado",
		IssuedAt: strptr("2026-12-01"), SubtotalCents: 100000, TaxCents: 16000, IVACents: 16000, TotalCents: 116000,
		Deductible: &deducible, PendingCreditableIVACents: 16000}
	repo := &cfdiGuardRepo{byUUID: ppd, doc: ppd}
	svc := appreconciliation.IngestionService{Repo: repo,
		Tenants: fakeTenants{t: &tenant.Tenant{ID: "t1", RFC: "DEM010101AAA", ApprovalLimitCents: 500000}}}
	actor := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Admin", Role: "admin"}
	rep, err := svc.CreateManual(context.Background(), actor, &rec.Document{
		BatchID: "b1", FundingSourceID: "f1", Kind: "cfdi", Origin: "cfdi",
		IssuerRFC: "ABC010101AA1", ReceiverRFC: "DEM010101AAA", Folio: "REP-1",
		UUID: "12345678-1234-1234-1234-1234567890AC", CFDIType: "P", CFDIStatus: "vigente",
		RelatedUUIDs: []string{ppd.UUID}, IssuedAt: strptr("2026-12-05"), Currency: "MXN",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.CFDIType != "P" || len(rep.RelatedUUIDs) != 1 || rep.ExtractionProvenance == "" {
		t.Fatalf("REP persistido: %+v", rep)
	}
	if repo.doc.PaymentComplementUUID != rep.UUID || !repo.doc.HasPaymentComplement || repo.doc.MissingComplement ||
		repo.doc.CreditableIVACents != 16000 || repo.doc.PendingCreditableIVACents != 0 {
		t.Fatalf("PPD ligado: %+v", repo.doc)
	}
}
