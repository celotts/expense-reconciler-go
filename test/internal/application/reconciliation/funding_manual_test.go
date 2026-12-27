package reconciliation_test

import (
	"context"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// fundingRepo: fuente con disponible fijo ($1,000) para probar sin fondos.
type fundingRepo struct {
	findingsRepo
	src *rec.FundingSource
}

func (r *fundingRepo) GetFunding(_ context.Context, tenantID, id string) (*rec.FundingSource, error) {
	if r.src == nil || r.src.TenantID != tenantID || r.src.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *r.src
	return &cp, nil
}
func (r *fundingRepo) CreateDocument(_ context.Context, d *rec.Document) error {
	cp := *d
	r.doc = &cp
	return nil
}
func (r *fundingRepo) FindBySHA256(_ context.Context, _, _ string) (*rec.Document, error) {
	return nil, shared.ErrNotFound
}

func sinFondosRepo(src *rec.FundingSource) *fundingRepo {
	return &fundingRepo{
		findingsRepo: findingsRepo{batch: decBatch("abierto")},
		src:          src,
	}
}

func assertSinFondos(t *testing.T, d *rec.Document, fundingID string) {
	t.Helper()
	if d == nil {
		t.Fatal("documento nil")
	}
	if d.FundingSourceID != fundingID {
		t.Fatalf("funding_source_id=%q, quiero %q (el elegido, no el del lote)", d.FundingSourceID, fundingID)
	}
	if d.Status != "requiere_revision" {
		t.Fatalf("status=%q, quiero requiere_revision; motivo=%q", d.Status, d.ReviewReason)
	}
	if d.ApprovalStatus != "pendiente" || !d.RequiresApproval || d.ApproverID != "" {
		t.Fatalf("no debe autoaprobarse: approval=%q requires=%v approver=%q", d.ApprovalStatus, d.RequiresApproval, d.ApproverID)
	}
	if !strings.Contains(d.ReviewReason, "Sin fondos suficientes") {
		t.Fatalf("motivo sin fondos: %q", d.ReviewReason)
	}
	found := false
	for _, f := range d.Findings {
		if f.Code == "SIN_FONDOS_FUENTE" {
			found = true
		}
	}
	if !found {
		t.Fatalf("falta hallazgo SIN_FONDOS_FUENTE: %+v", d.Findings)
	}
}

// Caso en vivo: captura manual $1,500 contra anticipo de Luis con $1,000.
func TestCreateManualAnticipoSinFondosQuedaEnRevision(t *testing.T) {
	repo := sinFondosRepo(&rec.FundingSource{
		ID: "anticipo-luis", TenantID: "t1", Name: "Anticipo de Luis Demo", Type: "anticipo",
		Currency: "MXN", OpeningBalanceCents: 100000, DisponibleCents: 100000,
		ResponsibleName: "Luis Demo", Active: true,
	})
	svc := appreconciliation.IngestionService{Repo: repo}
	actor := appreconciliation.Actor{ID: "u1", Name: "Admin Demo", TenantID: "t1", Role: "admin"}
	d, err := svc.CreateManual(context.Background(), actor, &rec.Document{
		BatchID: "b1", FundingSourceID: "anticipo-luis", Kind: "ticket",
		IssuerName: "Prueba sin fondos", IssuedAt: strptr("2026-12-19"),
		TotalCents: 150000, Currency: "MXN",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertSinFondos(t, d, "anticipo-luis")
}

func TestCreateManualCajaYTarjetaSinFondosQuedanEnRevision(t *testing.T) {
	cases := []struct {
		name string
		src  *rec.FundingSource
	}{
		{"caja", &rec.FundingSource{ID: "caja1", TenantID: "t1", Name: "Caja chica oficina", Type: "caja_chica",
			Currency: "MXN", FixedFundCents: 500000, DisponibleCents: 100000, Active: true}},
		{"tarjeta", &rec.FundingSource{ID: "tarj1", TenantID: "t1", Name: "Tarjeta corporativa", Type: "tarjeta",
			Currency: "MXN", CreditLimitCents: 100000, DisponibleCents: 100000, Active: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := sinFondosRepo(tc.src)
			svc := appreconciliation.IngestionService{Repo: repo}
			actor := appreconciliation.Actor{ID: "u1", Name: "Admin Demo", TenantID: "t1", Role: "admin"}
			d, err := svc.CreateManual(context.Background(), actor, &rec.Document{
				BatchID: "b1", FundingSourceID: tc.src.ID, Kind: "ticket",
				IssuerName: "Prueba sin fondos", IssuedAt: strptr("2026-12-19"),
				TotalCents: 150000, Currency: "MXN",
			})
			if err != nil {
				t.Fatal(err)
			}
			assertSinFondos(t, d, tc.src.ID)
		})
	}
}

// Subir archivo y editar también respetan fondos; aprobar se bloquea.
func TestUploadEditarYAprobarSinFondos(t *testing.T) {
	src := &rec.FundingSource{ID: "anticipo-luis", TenantID: "t1", Name: "Anticipo de Luis Demo",
		Type: "anticipo", Currency: "MXN", OpeningBalanceCents: 100000, DisponibleCents: 100000,
		ResponsibleName: "Luis Demo", Active: true}
	repo := sinFondosRepo(src)
	svc := appreconciliation.IngestionService{Repo: repo, Storage: &fakeStorage{}}
	actor := appreconciliation.Actor{ID: "u1", Name: "Admin Demo", TenantID: "t1", Role: "admin"}

	// CFDI de $1,160 contra anticipo de $1,000. La fecha de diciembre
	// cambia la cadena original: se vuelve a firmar con la llave de
	// prueba para que el bloqueo probado sea fondos, no sello inválido.
	results, err := svc.UploadWithFunding(context.Background(), actor, "b1", "anticipo-luis",
		[]appreconciliation.UploadFile{{Name: "factura.xml", Mime: "application/xml", Data: []byte(resignCFDI(strings.Replace(sampleCFDI, "2026-01-15", "2026-12-15", 1)))}})
	if err != nil || len(results) != 1 || results[0].Err != nil {
		t.Fatalf("upload: err=%v results=%+v", err, results)
	}
	assertSinFondos(t, results[0].Document, "anticipo-luis")

	// Aprobar ese gasto sin fondos debe rechazarse.
	contador := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	if _, err := svc.ApproveDocument(context.Background(), contador, results[0].Document.ID, "aprobado", "ok"); err == nil ||
		!strings.Contains(err.Error(), "Sin fondos suficientes") {
		t.Fatalf("aprobar sin fondos debe bloquearse: %v", err)
	}

	// Editar un gasto validado de banco hacia el anticipo sin fondos.
	repo.doc = &rec.Document{ID: "d9", TenantID: "t1", BatchID: "b1", FundingSourceID: "banco1",
		Kind: "ticket", Status: "validado", IssuerName: "Prueba sin fondos",
		IssuedAt: strptr("2026-12-19"), TotalCents: 150000, Currency: "MXN",
		CreatedBy: "u1", ApprovalStatus: "aprobado", ExtractionStatus: "no_aplica"}
	edited, err := svc.UpdateDocument(context.Background(), actor, &rec.Document{
		ID: "d9", BatchID: "b1", FundingSourceID: "anticipo-luis", Kind: "ticket",
		IssuerName: "Prueba sin fondos", IssuedAt: strptr("2026-12-19"),
		TotalCents: 150000, Currency: "MXN",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertSinFondos(t, edited, "anticipo-luis")
}

// Extemporáneo: aprobarlo con motivo tampoco salta los fondos actuales.
func TestApproveExtemporaneoSinFondosSeBloquea(t *testing.T) {
	repo := sinFondosRepo(&rec.FundingSource{ID: "anticipo-luis", TenantID: "t1", Name: "Anticipo de Luis Demo",
		Type: "anticipo", Currency: "MXN", OpeningBalanceCents: 100000, DisponibleCents: 100000,
		ResponsibleName: "Luis Demo", Active: true})
	repo.doc = &rec.Document{ID: "d-ext", TenantID: "t1", BatchID: "b1", FundingSourceID: "anticipo-luis",
		Kind: "ticket", Status: "requiere_revision", IssuerName: "Prueba sin fondos",
		IssuedAt: strptr("2026-11-15"), TotalCents: 150000, Currency: "MXN", CreatedBy: "u1",
		ApprovalStatus: "pendiente", RequiresApproval: true, Extemporaneous: true,
		ExtractionStatus: "no_aplica"}
	svc := appreconciliation.IngestionService{Repo: repo}
	contador := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	if _, err := svc.ApproveDocument(context.Background(), contador, "d-ext", "aprobado", "llegó tarde por falla técnica"); err == nil ||
		!strings.Contains(err.Error(), "Sin fondos suficientes") {
		t.Fatalf("aprobar extemporáneo sin fondos debe bloquearse: %v", err)
	}
	if repo.doc.ApprovalStatus == "aprobado" {
		t.Fatal("no debe quedar aprobado sin fondos")
	}
}

// No es duplicado: al restaurarlo se revalida; sin fondos regresa en
// revisión pendiente, no validado ni aprobado en silencio.
func TestNotDuplicateSinFondosRegresaEnRevision(t *testing.T) {
	repo, svc := dupFixture()
	repo.src = &rec.FundingSource{ID: "anticipo-luis", TenantID: "t1", Name: "Anticipo de Luis Demo",
		Type: "anticipo", Currency: "MXN", OpeningBalanceCents: 100000, DisponibleCents: 100000,
		ResponsibleName: "Luis Demo", Active: true}
	repo.doc.FundingSourceID = "anticipo-luis"
	repo.doc.TotalCents = 150000
	repo.doc.SubtotalCents = 150000
	repo.doc.ResponsibleName = "Luis Demo"
	ctx := context.Background()
	digi := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Digi", Role: "digitalizador"}
	if _, err := svc.RequestNotDuplicate(ctx, digi, "doc-dup", "dos compras iguales, cargos distintos"); err != nil {
		t.Fatal(err)
	}
	admin := appreconciliation.Actor{ID: "u2", TenantID: "t1", Name: "Admin", Role: "admin"}
	doc, rev, err := svc.DecideNotDuplicate(ctx, admin, "doc-dup", "aprobado", "comparé contra el original")
	if err != nil {
		t.Fatal(err)
	}
	if rev.Status != "aprobado" || doc.DuplicateOf != nil {
		t.Fatalf("la decisión no duplicado se respeta: doc=%+v rev=%+v", doc, rev)
	}
	assertSinFondos(t, doc, "anticipo-luis")
}
