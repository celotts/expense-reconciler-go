package reconciliation_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type fakeOperationRepo struct {
	rec.Repository
	snap  *rec.OperationSnapshot
	items []rec.PendingApproval
}

func (f *fakeOperationRepo) OperationSnapshot(_ context.Context, tenantID string) (*rec.OperationSnapshot, error) {
	if tenantID != "t1" {
		return nil, shared.ErrNotFound
	}
	return f.snap, nil
}

func (f *fakeOperationRepo) ListPendingApprovalsPage(_ context.Context, tenantID, _ string, p shared.PageRequest) ([]rec.PendingApproval, int64, error) {
	if tenantID != "t1" {
		return nil, 0, shared.ErrNotFound
	}
	return f.items, int64(len(f.items)), nil
}

func opSnapshot() *rec.OperationSnapshot {
	old := time.Now().Add(-8 * 24 * time.Hour)
	return &rec.OperationSnapshot{
		TenantName: "Empresa Prueba", TenantRFC: "ABC010101AA1", ApprovalLimitCents: 500000,
		ActiveAdmins: 1, ActiveContadores: 1, ActiveUsers: 2,
		ActiveFunding: 1, BankFunding: 1, OpenBatches: 1, TotalBatches: 1,
		Documents: 3, DocumentsReview: 1, Transactions: 2, TransactionsUnmatched: 1,
		BankStatements: 1, Matches: 1, OpenPeriods: 1,
		PendingApprovals: 2, PendingSinFondos: 1, PendingGasto: 1,
		PendingOver3Days: 1, PendingOver7Days: 1, PendingTotalCents: 123400,
		OldestPendingAt: &old,
	}
}

func TestChecklistEstadoRealYLímites(t *testing.T) {
	svc := appreconciliation.OperationService{Repo: &fakeOperationRepo{snap: opSnapshot()}}
	contador := appreconciliation.Actor{ID: "u-c", TenantID: "t1", Name: "Contador", Role: "contador"}
	out, err := svc.Checklist(context.Background(), contador)
	if err != nil {
		t.Fatal(err)
	}
	if out.CanDecide {
		t.Fatal("contador no decide: can_decide debe ser false")
	}
	if !strings.Contains(out.RoleNote, "solo del administrador") {
		t.Fatalf("nota de rol contador: %q", out.RoleNote)
	}
	byID := map[string]appreconciliation.OnboardingStep{}
	for _, st := range out.Steps {
		byID[st.ID] = st
	}
	if byID["equipo"].Status != "atencion" || !strings.Contains(byID["equipo"].NextAction, "segundo administrador") {
		t.Fatalf("un solo admin debe avisar cuello de botella: %+v", byID["equipo"])
	}
	if byID["comprobantes"].Status != "atencion" || byID["aprobaciones"].Status != "atencion" {
		t.Fatalf("revisión/aprobaciones con pendientes = atención: %+v %+v", byID["comprobantes"], byID["aprobaciones"])
	}
	if byID["fuentes"].Status != "listo" || out.ProgressPct <= 0 || out.ProgressPct >= 100 {
		t.Fatalf("progreso real parcial: %d %+v", out.ProgressPct, byID["fuentes"])
	}
	joined := strings.Join(out.Limits, " ")
	for _, want := range []string{"No es sistema contable", "Solo el administrador decide", "máximo 20", "no se envía correo"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("límite claro ausente %q en %q", want, joined)
		}
	}
	// Otro tenant: no se filtra estado ajeno.
	otro := appreconciliation.Actor{ID: "u-x", TenantID: "t2", Role: "admin"}
	if _, err := svc.Checklist(context.Background(), otro); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("tenant ajeno debe ser 404: %v", err)
	}
}

func TestResumenPreparacionContadorNoDecide(t *testing.T) {
	svc := appreconciliation.OperationService{Repo: &fakeOperationRepo{snap: opSnapshot()}}
	for _, role := range []string{"digitalizador", "aprobador", "lectura"} {
		a := appreconciliation.Actor{ID: "u-x", TenantID: "t1", Role: role}
		if _, err := svc.Summary(context.Background(), a); !errors.Is(err, shared.ErrForbidden) {
			t.Fatalf("rol %s fuera del resumen: %v", role, err)
		}
	}
	contador := appreconciliation.Actor{ID: "u-c", TenantID: "t1", Role: "contador"}
	out, err := svc.Summary(context.Background(), contador)
	if err != nil {
		t.Fatal(err)
	}
	if out.CanDecide || out.ByCategory[rec.ApprovalCategorySinFondos] != 1 || out.OldestPendingDays < 7 {
		t.Fatalf("resumen contador: %+v", out)
	}
	if len(out.Reminders) == 0 || out.Reminders[0].Level != "alta" || len(out.Preparation) == 0 {
		t.Fatalf("recordatorios/preparación: %+v %+v", out.Reminders, out.Preparation)
	}
	if !strings.Contains(out.DelegationNote, "nunca la decisión") {
		t.Fatalf("delegación sin decidir: %q", out.DelegationNote)
	}
}

func TestPrioridadYElegibilidadLote(t *testing.T) {
	now := time.Now()
	sinFondos := rec.PendingApproval{Category: rec.ApprovalCategorySinFondos, Categories: []string{rec.ApprovalCategorySinFondos}, CanDecide: true, DocumentID: "d1", TotalCents: 100}
	if p, _, _ := rec.PriorityForApproval(sinFondos, now); p != "alta" {
		t.Fatalf("sin fondos prioridad alta, no %s", p)
	}
	if rec.BatchApprovalBlockReason(sinFondos) == "" {
		t.Fatal("sin fondos nunca entra en lote")
	}
	gasto := rec.PendingApproval{Category: rec.ApprovalCategoryGasto, Categories: []string{rec.ApprovalCategoryGasto}, CanDecide: true, DocumentID: "d2", TotalCents: 100, CreatedAt: now}
	if rec.BatchApprovalBlockReason(gasto) != "" {
		t.Fatal("gasto puro ajeno sí entra en lote")
	}
	propio := gasto
	propio.CanDecide = false
	if rec.BatchApprovalBlockReason(propio) == "" {
		t.Fatal("lo propio no entra ni en lote")
	}
}

func TestLoteSeguroFailClosedYSoloAdmin(t *testing.T) {
	total := int64(50000)
	repo := &fakeOperationRepo{snap: opSnapshot(), items: []rec.PendingApproval{
		{ID: "d1", DocumentID: "d1", Category: rec.ApprovalCategoryGasto, Categories: []string{rec.ApprovalCategoryGasto}, TotalCents: total, RequestedBy: "u-digi"},
		{ID: "d2", DocumentID: "d2", Category: rec.ApprovalCategorySinFondos, Categories: []string{rec.ApprovalCategorySinFondos}, TotalCents: total, RequestedBy: "u-digi"},
	}}
	svc := appreconciliation.OperationService{Repo: repo}
	decididos := []string{}
	decide := func(_ context.Context, _ appreconciliation.Actor, id, _ string, _ *int64) error {
		decididos = append(decididos, id)
		return nil
	}
	items := []appreconciliation.BatchApprovalItem{{DocumentID: "d1", ExpectedTotalCents: &total}, {DocumentID: "d2", ExpectedTotalCents: &total}}
	contador := appreconciliation.Actor{ID: "u-c", TenantID: "t1", Role: "contador"}
	if _, err := svc.BatchApprove(context.Background(), contador, items, "revisé el lote completo", decide); !errors.Is(err, shared.ErrForbidden) {
		t.Fatalf("contador no decide en lote: %v", err)
	}
	admin := appreconciliation.Actor{ID: "u-admin", TenantID: "t1", Name: "Admin", Role: "admin"}
	results, err := svc.BatchApprove(context.Background(), admin, items, "revisé el lote completo", decide)
	if err == nil || len(decididos) != 0 {
		t.Fatalf("con un inelegible no se aprueba ninguno: err=%v decididos=%v", err, decididos)
	}
	if len(results) != 2 || results[1].Status != "bloqueado" {
		t.Fatalf("detalle por fila: %+v", results)
	}
	// Solo el elegible: aprueba revalidando por la decisión individual.
	results, err = svc.BatchApprove(context.Background(), admin, items[:1], "revisé contra el original", decide)
	if err != nil || len(decididos) != 1 || results[0].Status != "aprobado" {
		t.Fatalf("lote elegible: err=%v decididos=%v results=%+v", err, decididos, results)
	}
	// Total cambiado = bloqueado, sin decidir.
	otroTotal := int64(1)
	decididos = nil
	if _, err := svc.BatchApprove(context.Background(), admin,
		[]appreconciliation.BatchApprovalItem{{DocumentID: "d1", ExpectedTotalCents: &otroTotal}},
		"revisé contra el original", decide); err == nil || len(decididos) != 0 {
		t.Fatalf("total cambiado bloquea: err=%v decididos=%v", err, decididos)
	}
}
