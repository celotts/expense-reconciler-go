package reconciliation_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// fakeRepo (reprocess_test.go) no traía GetBatch: aprobar/releer ahora
// verifican lote abierto, así que en pruebas el lote está abierto.
func (f *fakeRepo) GetBatch(_ context.Context, tenantID, id string) (*rec.Batch, error) {
	return &rec.Batch{ID: id, TenantID: tenantID, Status: "abierto"}, nil
}

type findingsRepo struct {
	rec.Repository
	batch   *rec.Batch
	batches []rec.Batch
	doc     *rec.Document
	docs    []rec.Document
	txn     *rec.BankTransaction
	matched bool
}

func (r *findingsRepo) GetBatch(_ context.Context, tenantID, id string) (*rec.Batch, error) {
	if r.batch == nil || r.batch.TenantID != tenantID || r.batch.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *r.batch
	return &cp, nil
}
func (r *findingsRepo) ListBatches(_ context.Context, _ string) ([]rec.Batch, error) {
	return r.batches, nil
}
func (r *findingsRepo) CreateBatch(_ context.Context, b *rec.Batch) error {
	cp := *b
	r.batch = &cp
	r.batches = append(r.batches, cp)
	return nil
}
func (r *findingsRepo) NextFolioSeq(_ context.Context, _ string, _, _ int) (int, error) {
	return 1, nil
}
func (r *findingsRepo) UpdateBatchStatus(_ context.Context, _, id, status, _ string) error {
	if r.batch != nil && r.batch.ID == id {
		r.batch.Status = status
	}
	return nil
}
func (r *findingsRepo) BatchPendingCounts(_ context.Context, _, _ string) (int, int, int, error) {
	return 0, 0, 0, nil
}
func (r *findingsRepo) GetFunding(_ context.Context, tenantID, id string) (*rec.FundingSource, error) {
	return &rec.FundingSource{ID: id, TenantID: tenantID, Name: "Caja", Type: "caja_chica", Currency: "MXN", FixedFundCents: 500000, DisponibleCents: 500000, Active: true}, nil
}
func (r *findingsRepo) GetDocument(_ context.Context, tenantID, id string) (*rec.Document, error) {
	if r.doc == nil || r.doc.TenantID != tenantID || r.doc.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *r.doc
	return &cp, nil
}
func (r *findingsRepo) UpdateDocument(_ context.Context, d *rec.Document) error {
	cp := *d
	r.doc = &cp
	return nil
}
func (r *findingsRepo) ListDocuments(_ context.Context, _, _, _, _ string) ([]rec.Document, error) {
	return r.docs, nil
}
func (r *findingsRepo) ListTransactions(_ context.Context, _, _, _ string) ([]rec.BankTransaction, error) {
	return nil, nil
}
func (r *findingsRepo) FindDuplicateContent(_ context.Context, _ *rec.Document) (*rec.Document, error) {
	return nil, shared.ErrNotFound
}
func (r *findingsRepo) GetTransaction(_ context.Context, tenantID, id string) (*rec.BankTransaction, error) {
	if r.txn == nil || r.txn.TenantID != tenantID || r.txn.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *r.txn
	return &cp, nil
}
func (r *findingsRepo) CreateMatches(_ context.Context, _, _, _ string, _ []string, _ string, _ map[string]int, _ map[string]string) ([]rec.Match, error) {
	r.matched = true
	return nil, nil
}
func (r *findingsRepo) UnmatchedDocuments(_ context.Context, _, _ string) ([]rec.Document, error) {
	return r.docs, nil
}
func (r *findingsRepo) UnmatchedTransactions(_ context.Context, _, _ string) ([]rec.BankTransaction, error) {
	if r.txn == nil {
		return nil, nil
	}
	return []rec.BankTransaction{*r.txn}, nil
}

func strptr(s string) *string { return &s }

func decBatch(status string) *rec.Batch {
	return &rec.Batch{ID: "b1", TenantID: "t1", Folio: "LOT-2026-12-001",
		PeriodYear: 2026, PeriodMonth: 12, Status: status, FundingSourceID: "f1"}
}

func manualDoc(issued string) *rec.Document {
	d := &rec.Document{ID: "d1", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", Kind: "manual",
		SubtotalCents: 10000, TotalCents: 10000, Currency: "MXN", CreatedBy: "u1"}
	if issued != "" {
		d.IssuedAt = strptr(issued)
	}
	return d
}

func TestFinalizeExtemporaneoExigeAprobacion(t *testing.T) {
	repo := &findingsRepo{batch: decBatch("abierto")}
	svc := appreconciliation.IngestionService{Repo: repo}
	d := manualDoc("2026-11-15")
	if err := svc.Finalize(context.Background(), d, false, ""); err != nil {
		t.Fatal(err)
	}
	if !d.Extemporaneous || d.Status != "requiere_revision" || d.ApprovalStatus != "pendiente" || !d.RequiresApproval {
		t.Fatalf("extemporáneo debe quedar en revisión con aprobación pendiente: %+v", d)
	}
	if !strings.Contains(d.ReviewReason, "noviembre 2026") || !strings.Contains(d.ReviewReason, "diciembre 2026") {
		t.Fatalf("el motivo debe explicar los dos periodos: %q", d.ReviewReason)
	}
	found := false
	for _, f := range d.Findings {
		if f.Code == "EXTEMPORANEO" {
			found = true
		}
	}
	if !found {
		t.Fatalf("debe traer hallazgo EXTEMPORANEO: %+v", d.Findings)
	}
	// Ejercicio anterior: error, requiere contador.
	d2 := manualDoc("2025-12-15")
	_ = svc.Finalize(context.Background(), d2, false, "")
	if d2.ApprovalStatus != "pendiente" || !strings.Contains(d2.ReviewReason, "ejercicio anterior") {
		t.Fatalf("ejercicio anterior: %+v", d2)
	}
	// Aprobación ya dada por contador no se reabre al editar.
	d3 := manualDoc("2026-11-15")
	d3.ApprovalStatus, d3.ApproverID, d3.ApprovalReason = "aprobado", "u9", "Autorizado por atraso del proveedor"
	_ = svc.Finalize(context.Background(), d3, false, "")
	if d3.ApprovalStatus != "aprobado" || d3.Status != "validado" {
		t.Fatalf("aprobación previa se conserva: %+v", d3)
	}
	// Aritmética manda sobre extemporáneo, pero la aprobación queda pendiente.
	d4 := manualDoc("2026-11-15")
	d4.SubtotalCents, d4.TaxCents, d4.TotalCents = 10000, 1600, 99999
	_ = svc.Finalize(context.Background(), d4, false, "")
	if !strings.Contains(d4.ReviewReason, "aritmética") || d4.ApprovalStatus != "pendiente" {
		t.Fatalf("aritmética no se pisa y aprobación pendiente: %+v", d4)
	}
}

func TestFinalizeFechas(t *testing.T) {
	repo := &findingsRepo{batch: decBatch("abierto")}
	svc := appreconciliation.IngestionService{Repo: repo}
	for _, tc := range []struct{ issued, want string }{
		{"2999-01-01", "futura"},
		{"", "Falta la fecha"},
		{"2026-13-40", "no es válida"},
	} {
		d := manualDoc(tc.issued)
		_ = svc.Finalize(context.Background(), d, false, "")
		if d.Status != "requiere_revision" || !strings.Contains(d.ReviewReason, tc.want) {
			t.Fatalf("fecha %q: %+v", tc.issued, d)
		}
	}
	// Sin fecha pero pendiente de lectura: se conserva el motivo pendiente.
	d := manualDoc("")
	_ = svc.Finalize(context.Background(), d, true, "No se pudo leer automáticamente.")
	if d.ReviewReason != "No se pudo leer automáticamente." {
		t.Fatalf("pendiente no se pisa: %+v", d)
	}
}

func extempDoc() *rec.Document {
	d := manualDoc("2026-11-15")
	d.Status = "requiere_revision"
	d.Extemporaneous = true
	d.RequiresApproval = true
	d.ApprovalStatus = "pendiente"
	d.ReviewReason = "El comprobante es de noviembre 2026 y se está procesando en el lote de diciembre 2026: llegó extemporáneo y requiere aprobación del administrador."
	return d
}

func TestApproveExtemporaneoSoloAdminConMotivo(t *testing.T) {
	repo := &findingsRepo{batch: decBatch("abierto"), doc: extempDoc()}
	svc := appreconciliation.IngestionService{Repo: repo}
	if _, err := svc.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Aprobador", TenantID: "t1", Role: "aprobador"}, "d1", "aprobado", "ok"); err == nil {
		t.Fatal("aprobador no aprueba extemporáneos")
	}
	if _, err := svc.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Contador", TenantID: "t1", Role: "contador"}, "d1", "aprobado", "ok"); !errors.Is(err, shared.ErrForbidden) {
		t.Fatalf("contador no decide extemporáneos: %v", err)
	}
	if _, err := svc.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}, "d1", "aprobado", ""); err == nil {
		t.Fatal("aprobar extemporáneo sin motivo debe fallar")
	}
	got, err := svc.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}, "d1", "aprobado", "Llegó tarde del proveedor, se registra en diciembre")
	if err != nil || got.Status != "validado" || got.ReviewReason != "" || got.ApprovalStatus != "aprobado" {
		t.Fatalf("aprobado extemporáneo valida: %+v err=%v", got, err)
	}
	// Rechazo queda en requiere_revision.
	repo.doc = extempDoc()
	got, err = svc.ApproveDocument(context.Background(), appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}, "d1", "rechazado", "No corresponde a este lote")
	if err != nil || got.Status != "requiere_revision" || got.ApprovalStatus != "rechazado" {
		t.Fatalf("rechazado: %+v err=%v", got, err)
	}
}

func TestLoteCerradoBloqueaMutaciones(t *testing.T) {
	doc := extempDoc()
	doc.UUID = "U1"
	doc.StoragePath = "t1/b1/d1/ticket.jpg"
	repo := &findingsRepo{batch: decBatch("cerrado"), doc: doc}
	svc := appreconciliation.IngestionService{Repo: repo, Storage: &fakeStorage{data: []byte("x")}}
	contador := appreconciliation.Actor{ID: "u2", Name: "Contador", TenantID: "t1", Role: "contador"}
	admin := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	if _, err := svc.ApproveDocument(context.Background(), admin, "d1", "aprobado", "motivo"); err == nil || !strings.Contains(err.Error(), "cerrado") {
		t.Fatalf("aprobar en lote cerrado: %v", err)
	}
	// Spot-check solo lo firma el admin: con contador el error sería de
	// rol y no probaría el bloqueo por lote cerrado.
	if _, err := svc.SpotCheck(context.Background(), admin, "d1", "correcto"); err == nil || !strings.Contains(err.Error(), "cerrado") {
		t.Fatalf("muestra en lote cerrado: %v", err)
	}
	if _, err := svc.VerifySAT(context.Background(), contador, "d1"); err == nil || !strings.Contains(err.Error(), "cerrado") {
		t.Fatalf("SAT en lote cerrado: %v", err)
	}
	if _, err := svc.ReprocessDocument(context.Background(), contador, "d1"); err == nil || !strings.Contains(err.Error(), "cerrado") {
		t.Fatalf("releer en lote cerrado: %v", err)
	}
}

func TestCloseNoSaltaAprobacionPendienteNiConOverride(t *testing.T) {
	repo := &findingsRepo{batch: decBatch("abierto"), docs: []rec.Document{*extempDoc()}}
	svc := appreconciliation.BatchService{Repo: repo}
	admin := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	if _, err := svc.Close(context.Background(), admin, "b1", "cierro igual", true); err == nil || !strings.Contains(err.Error(), "aprobación pendiente") {
		t.Fatalf("override no salta aprobación extemporánea: %v", err)
	}
	approved := *extempDoc()
	approved.ApprovalStatus, approved.Status, approved.ReviewReason = "aprobado", "validado", ""
	repo.docs = []rec.Document{approved}
	got, err := svc.Close(context.Background(), admin, "b1", "", false)
	if err != nil || got.Status != "cerrado" {
		t.Fatalf("con aprobación dada sí cierra: %+v err=%v", got, err)
	}
}

func TestCreateNoReabrePeriodoCerradoSalvoComplementario(t *testing.T) {
	closed := *decBatch("cerrado")
	repo := &findingsRepo{batch: decBatch("cerrado"), batches: []rec.Batch{closed}}
	svc := appreconciliation.BatchService{Repo: repo}
	admin := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	if _, err := svc.Create(context.Background(), admin, "f1", 2026, 12, 0, nil, false); err == nil || !strings.Contains(err.Error(), "complementario") {
		t.Fatalf("lote normal sobre periodo cerrado: %v", err)
	}
	parent := "b1"
	got, err := svc.Create(context.Background(), admin, "f1", 2026, 12, 0, &parent, true)
	if err != nil || !got.IsComplementary {
		t.Fatalf("complementario sí se permite: %+v err=%v", got, err)
	}
}

func TestMatchingNoConciliaExtemporaneoPendiente(t *testing.T) {
	doc := extempDoc()
	txn := &rec.BankTransaction{ID: "tx1", TenantID: "t1", BatchID: "b1", AmountCents: -10000, TxnDate: "2026-12-15"}
	repo := &findingsRepo{batch: decBatch("abierto"), doc: doc, docs: []rec.Document{*doc}, txn: txn}
	svc := appreconciliation.MatchingService{Repo: repo}
	admin := appreconciliation.Actor{ID: "u2", Name: "Admin", TenantID: "t1", Role: "admin"}
	if _, err := svc.Manual(context.Background(), admin, []string{"d1"}, "tx1"); err == nil || !strings.Contains(err.Error(), "extemporáneo") {
		t.Fatalf("manual extemporáneo pendiente: %v", err)
	}
	if repo.matched {
		t.Fatal("no debió crear conciliación")
	}
	sug, err := svc.Suggestions(context.Background(), "t1", "b1", 0, 366)
	if err != nil || len(sug) != 0 {
		t.Fatalf("sugerencias sin extemporáneo pendiente: %+v err=%v", sug, err)
	}
}
