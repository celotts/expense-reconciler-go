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

type fakeDupRepo struct {
	rec.Repository
	doc     *rec.Document
	batch   *rec.Batch
	src     *rec.FundingSource
	reviews []rec.DuplicateReview
}

func (f *fakeDupRepo) GetDocument(ctx context.Context, tenantID, id string) (*rec.Document, error) {
	if f.doc == nil || tenantID != f.doc.TenantID || id != f.doc.ID {
		return nil, shared.ErrNotFound
	}
	cp := *f.doc
	return &cp, nil
}
func (f *fakeDupRepo) GetBatch(ctx context.Context, tenantID, id string) (*rec.Batch, error) {
	if f.batch == nil || tenantID != f.batch.TenantID || id != f.batch.ID {
		return nil, shared.ErrNotFound
	}
	cp := *f.batch
	return &cp, nil
}
func (f *fakeDupRepo) GetAnnualClose(ctx context.Context, tenantID string, year int) (*rec.AnnualClose, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeDupRepo) GetAccountingPeriodByYearMonth(ctx context.Context, tenantID string, year, month int) (*rec.AccountingPeriod, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeDupRepo) FindDuplicateContent(ctx context.Context, d *rec.Document) (*rec.Document, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeDupRepo) GetFunding(ctx context.Context, tenantID, id string) (*rec.FundingSource, error) {
	if f.src != nil {
		if f.src.TenantID != tenantID || f.src.ID != id {
			return nil, shared.ErrNotFound
		}
		cp := *f.src
		return &cp, nil
	}
	return &rec.FundingSource{ID: id, TenantID: tenantID, Name: "Banco principal", Type: "banco", Currency: "MXN", OpeningBalanceCents: 1000000, DisponibleCents: 1000000, Active: true}, nil
}
func (f *fakeDupRepo) CreateDuplicateReview(ctx context.Context, r *rec.DuplicateReview) error {
	f.reviews = append(f.reviews, *r)
	return nil
}
func (f *fakeDupRepo) LatestDuplicateReview(ctx context.Context, tenantID, documentID string) (*rec.DuplicateReview, error) {
	for i := len(f.reviews) - 1; i >= 0; i-- {
		if f.reviews[i].TenantID == tenantID && f.reviews[i].DocumentID == documentID {
			cp := f.reviews[i]
			return &cp, nil
		}
	}
	return nil, shared.ErrNotFound
}
func (f *fakeDupRepo) DecideDuplicateReviewTx(ctx context.Context, tenantID, reviewID, status, decidedBy, decidedByName, decisionReason string, restored *rec.Document) (*rec.DuplicateReview, error) {
	for i := range f.reviews {
		if f.reviews[i].TenantID == tenantID && f.reviews[i].ID == reviewID {
			if f.reviews[i].Status != rec.DuplicateReviewPending {
				return nil, shared.Conflict("ya decidida")
			}
			f.reviews[i].Status = status
			f.reviews[i].DecidedBy = decidedBy
			f.reviews[i].DecisionReason = decisionReason
			if restored != nil {
				f.reviews[i].RestoredStatus = restored.Status
				f.doc.Status = restored.Status
				f.doc.DuplicateOf = nil
				f.doc.ReviewReason = restored.ReviewReason
				f.doc.Extemporaneous = restored.Extemporaneous
				f.doc.ApprovalStatus = restored.ApprovalStatus
				f.doc.RequiresApproval = restored.RequiresApproval
				f.doc.ApprovalReason = restored.ApprovalReason
				f.doc.Findings = restored.Findings
			}
			cp := f.reviews[i]
			return &cp, nil
		}
	}
	return nil, shared.ErrNotFound
}

func dupFixture() (*fakeDupRepo, appreconciliation.IngestionService) {
	orig := "doc-original"
	issued := "2026-12-01"
	repo := &fakeDupRepo{
		doc: &rec.Document{ID: "doc-dup", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", Kind: "ticket",
			Status: "duplicado", DuplicateOf: &orig, IssuerName: "Café", IssuedAt: &issued,
			SubtotalCents: 10000, TotalCents: 10000, Currency: "MXN", Origin: "manual",
			ExtractionStatus: "no_aplica", ReviewReason: "Parece el mismo comprobante."},
		batch: &rec.Batch{ID: "b1", TenantID: "t1", FundingSourceID: "f1", PeriodYear: 2026, PeriodMonth: 12, Status: "abierto"},
	}
	return repo, appreconciliation.IngestionService{Repo: repo}
}

func TestNotDuplicateReasonRequiredAndRole(t *testing.T) {
	_, svc := dupFixture()
	ctx := context.Background()
	digi := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Digi", Role: "digitalizador"}
	if _, err := svc.RequestNotDuplicate(ctx, digi, "doc-dup", "  "); err == nil || !strings.Contains(err.Error(), "motivo") {
		t.Fatalf("motivo vacío debe fallar: %v", err)
	}
	lectura := appreconciliation.Actor{ID: "u9", TenantID: "t1", Name: "Leo", Role: "lectura"}
	if _, err := svc.RequestNotDuplicate(ctx, lectura, "doc-dup", "dos compras iguales"); err == nil {
		t.Fatal("rol lectura no debe solicitar")
	}
}

func TestNotDuplicateOtherTenant404(t *testing.T) {
	_, svc := dupFixture()
	other := appreconciliation.Actor{ID: "u1", TenantID: "otra-empresa", Name: "Digi", Role: "digitalizador"}
	if _, err := svc.RequestNotDuplicate(context.Background(), other, "doc-dup", "dos compras"); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("otro tenant debe ser 404: %v", err)
	}
	contadorOtro := appreconciliation.Actor{ID: "u2", TenantID: "otra-empresa", Name: "Admin", Role: "admin"}
	if _, _, err := svc.DecideNotDuplicate(context.Background(), contadorOtro, "doc-dup", "aprobado", "revisé"); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("decidir en otro tenant debe ser 404: %v", err)
	}
}

func TestNotDuplicateApproveRestoresAndNoSelfApproval(t *testing.T) {
	repo, svc := dupFixture()
	ctx := context.Background()
	contador := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Conta", Role: "contador"}
	if _, err := svc.RequestNotDuplicate(ctx, contador, "doc-dup", "dos compras iguales el mismo día, cargos distintos"); err != nil {
		t.Fatal(err)
	}
	if repo.doc.Status != "duplicado" {
		t.Fatal("pendiente: sigue duplicado fuera de totales")
	}
	// Contador no decide (solo administrador), ni siquiera lo que pidió.
	if _, _, err := svc.DecideNotDuplicate(ctx, contador, "doc-dup", "aprobado", "yo mismo"); !errors.Is(err, shared.ErrForbidden) {
		t.Fatalf("contador decidir debe ser prohibido: %v", err)
	}
	// Rol sin permiso de decidir.
	digi := appreconciliation.Actor{ID: "u3", TenantID: "t1", Name: "Digi", Role: "digitalizador"}
	if _, _, err := svc.DecideNotDuplicate(ctx, digi, "doc-dup", "aprobado", "revisé"); err == nil {
		t.Fatal("digitalizador no decide")
	}
	admin := appreconciliation.Actor{ID: "u2", TenantID: "t1", Name: "Admin", Role: "admin"}
	doc, rev, err := svc.DecideNotDuplicate(ctx, admin, "doc-dup", "aprobado", "comparé contra el original: folios y cargos distintos")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Status != "validado" || doc.DuplicateOf != nil || rev.Status != "aprobado" || rev.RestoredStatus != "validado" {
		t.Fatalf("aprobado debe regresar sumando validado: doc=%+v rev=%+v", doc, rev)
	}
}

func TestNotDuplicateRejectKeepsDuplicate(t *testing.T) {
	repo, svc := dupFixture()
	ctx := context.Background()
	digi := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Digi", Role: "digitalizador"}
	if _, err := svc.RequestNotDuplicate(ctx, digi, "doc-dup", "creo que son dos compras"); err != nil {
		t.Fatal(err)
	}
	contador := appreconciliation.Actor{ID: "u2", TenantID: "t1", Name: "Conta", Role: "contador"}
	if _, _, err := svc.DecideNotDuplicate(ctx, contador, "doc-dup", "rechazado", "mismo folio"); !errors.Is(err, shared.ErrForbidden) {
		t.Fatalf("contador no decide: %v", err)
	}
	admin := appreconciliation.Actor{ID: "u2", TenantID: "t1", Name: "Admin", Role: "admin"}
	if _, _, err := svc.DecideNotDuplicate(ctx, admin, "doc-dup", "rechazado", ""); err == nil {
		t.Fatal("decisión sin motivo debe fallar")
	}
	doc, rev, err := svc.DecideNotDuplicate(ctx, admin, "doc-dup", "rechazado", "mismo folio y mismo cargo: sí es duplicado")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Status != "duplicado" || doc.DuplicateOf == nil || rev.Status != "rechazado" {
		t.Fatalf("rechazado sigue duplicado: doc=%+v rev=%+v", doc, rev)
	}
	if repo.doc.Status != "duplicado" {
		t.Fatal("el documento guardado sigue duplicado")
	}
}
