package reconciliation_test

import (
	"context"
	"errors"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type fakeApprovalRepo struct {
	rec.Repository
	category string
	page     shared.PageRequest
	items    []rec.PendingApproval
}

func (f *fakeApprovalRepo) ListPendingApprovalsPage(_ context.Context, tenantID, category string, p shared.PageRequest) ([]rec.PendingApproval, int64, error) {
	if tenantID != "t1" {
		return nil, 0, shared.ErrNotFound
	}
	f.category, f.page = category, p
	return f.items, int64(len(f.items)), nil
}

func TestBandejaAprobacionesSoloAdmin(t *testing.T) {
	repo := &fakeApprovalRepo{items: []rec.PendingApproval{
		{ID: "d1", DocumentID: "d1", Category: rec.ApprovalCategoryExtemporaneo, RequestedBy: "u-admin"},
		{ID: "d2", DocumentID: "d2", Category: rec.ApprovalCategorySinFondos, RequestedBy: "u-digi"},
		{ID: "a1", DocumentID: "d3", Category: rec.ApprovalCategoryReverso, RequestedBy: "u-conta"},
	}}
	svc := appreconciliation.ApprovalInboxService{Repo: repo}
	for _, role := range []string{"contador", "aprobador", "digitalizador", "lectura"} {
		actor := appreconciliation.Actor{ID: "u-x", TenantID: "t1", Name: "Nivel inferior", Role: role}
		if _, _, err := svc.List(context.Background(), actor, "", shared.PageRequest{Page: 1, PageSize: 10}); !errors.Is(err, shared.ErrForbidden) {
			t.Fatalf("rol %s en bandeja debe ser prohibido: %v", role, err)
		}
	}
	admin := appreconciliation.Actor{ID: "u-admin", TenantID: "t1", Name: "Admin", Role: "admin"}
	items, total, err := svc.List(context.Background(), admin, "sin_fondos", shared.PageRequest{Page: 2, PageSize: 10})
	if err != nil || total != 3 || len(items) != 3 {
		t.Fatalf("bandeja admin: items=%+v total=%d err=%v", items, total, err)
	}
	if repo.category != "sin_fondos" || repo.page.Page != 2 || repo.page.PageSize != 10 {
		t.Fatalf("filtro/paginación no llegaron al repo: %q %+v", repo.category, repo.page)
	}
	// Nadie aprueba lo suyo: la fila propia se ve sin poder decidir.
	if items[0].CanDecide {
		t.Fatal("lo creado por el propio administrador no debe poder decidirlo él")
	}
	if !items[1].CanDecide || !items[2].CanDecide {
		t.Fatal("lo de otros sí lo decide el administrador")
	}
	if items[1].CategoryLabel != "Sin fondos" {
		t.Fatalf("etiqueta en español: %+v", items[1])
	}
	if _, _, err := svc.List(context.Background(), admin, "inventada", shared.PageRequest{}); err == nil {
		t.Fatal("categoría inventada debe fallar")
	}
}
