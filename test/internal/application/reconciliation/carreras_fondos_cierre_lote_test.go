package reconciliation_test

// Carreras fondos/cierre/lote (P1), parte unitaria: el candado por
// fuente se toma antes de crear el comprobante y, si no se obtiene,
// no se crea nada (fail-closed). La carrera real contra PostgreSQL
// vive en test/integration/cierre_carrera_test.go.

import (
	"context"
	"errors"
	"testing"

	app "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type carreraFakeRepo struct {
	rec.Repository
	lockErr    error
	lockCalls  int
	lockIDs    []string
	created    int
	events     []string
	createdDoc *rec.Document
}

func (f *carreraFakeRepo) GetBatch(ctx context.Context, tenantID, id string) (*rec.Batch, error) {
	return &rec.Batch{ID: id, TenantID: tenantID, Folio: "LOT-P1", PeriodYear: 2026, PeriodMonth: 12,
		Status: "abierto", FundingSourceID: "fuente-anticipo"}, nil
}
func (f *carreraFakeRepo) GetAnnualClose(ctx context.Context, tenantID string, year int) (*rec.AnnualClose, error) {
	return nil, shared.ErrNotFound
}
func (f *carreraFakeRepo) GetAccountingPeriodByYearMonth(ctx context.Context, tenantID string, year, month int) (*rec.AccountingPeriod, error) {
	return &rec.AccountingPeriod{TenantID: tenantID, PeriodYear: year, PeriodMonth: month, Status: rec.PeriodOpen}, nil
}
func (f *carreraFakeRepo) GetFunding(ctx context.Context, tenantID, id string) (*rec.FundingSource, error) {
	src := &rec.FundingSource{ID: id, TenantID: tenantID, Name: "Anticipo Luis", Type: "anticipo",
		Currency: "MXN", OpeningBalanceCents: 100000, ResponsibleName: "Luis", Active: true}
	src.ComputeLiveBalances()
	return src, nil
}
func (f *carreraFakeRepo) FindDuplicateContent(ctx context.Context, d *rec.Document) (*rec.Document, error) {
	return nil, nil
}
func (f *carreraFakeRepo) CreateDocument(ctx context.Context, d *rec.Document) error {
	f.created++
	f.events = append(f.events, "create")
	cp := *d
	f.createdDoc = &cp
	return nil
}
func (f *carreraFakeRepo) GetDocument(ctx context.Context, tenantID, id string) (*rec.Document, error) {
	if f.createdDoc != nil {
		return f.createdDoc, nil
	}
	return nil, shared.ErrNotFound
}
func (f *carreraFakeRepo) LockFundingSources(ctx context.Context, tenantID string, sourceIDs []string) (func(), error) {
	f.lockCalls++
	f.lockIDs = append([]string{}, sourceIDs...)
	f.events = append(f.events, "lock")
	if f.lockErr != nil {
		return nil, f.lockErr
	}
	return func() { f.events = append(f.events, "release") }, nil
}

func carreraManualDoc() *rec.Document {
	issued := "2026-12-10"
	return &rec.Document{
		BatchID: "lote-1", Kind: "manual", IssuerName: "Proveedor P1", Folio: "P1-1",
		IssuedAt: &issued, SubtotalCents: 60000, TotalCents: 60000, Currency: "MXN",
		ResponsibleName: "Luis", Category: "operacion",
	}
}

func TestCapturaManualTomaCandadoDeFondosAntesDeCrear(t *testing.T) {
	repo := &carreraFakeRepo{}
	svc := app.IngestionService{Repo: repo}
	actor := app.Actor{ID: "user-1", Name: "Luis", TenantID: "tenant-1", Role: "digitalizador"}
	doc, err := svc.CreateManual(context.Background(), actor, carreraManualDoc())
	if err != nil {
		t.Fatal(err)
	}
	if doc.Status != "validado" {
		t.Fatalf("estado=%s motivo=%s", doc.Status, doc.ReviewReason)
	}
	if repo.lockCalls != 1 || len(repo.lockIDs) != 1 || repo.lockIDs[0] != "fuente-anticipo" {
		t.Fatalf("candado no tomado sobre la fuente del lote: calls=%d ids=%v", repo.lockCalls, repo.lockIDs)
	}
	if len(repo.events) != 3 || repo.events[0] != "lock" || repo.events[1] != "create" || repo.events[2] != "release" {
		t.Fatalf("orden esperado lock->create->release, llegó %v", repo.events)
	}
}

func TestCapturaManualSinCandadoNoCreaNada(t *testing.T) {
	repo := &carreraFakeRepo{lockErr: shared.Conflict("hay otra operación usando los fondos de esa fuente; intenta de nuevo")}
	svc := app.IngestionService{Repo: repo}
	actor := app.Actor{ID: "user-1", Name: "Luis", TenantID: "tenant-1", Role: "digitalizador"}
	_, err := svc.CreateManual(context.Background(), actor, carreraManualDoc())
	if err == nil || !errors.Is(err, shared.ErrConflict) {
		t.Fatalf("se esperaba conflicto fail-closed, llegó: %v", err)
	}
	if repo.created != 0 {
		t.Fatalf("se creó el comprobante sin candado de fondos (created=%d)", repo.created)
	}
}
