package reconciliation

import (
	"context"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// approvalInboxRepo es opcional a propósito (como duplicateReviewRepo):
// no se amplía rec.Repository para no romper los fakes existentes; el
// repo real de Postgres pagina la bandeja en SQL con UNION + LIMIT/OFFSET.
type approvalInboxRepo interface {
	ListPendingApprovalsPage(ctx context.Context, tenantID, category string, p shared.PageRequest) ([]rec.PendingApproval, int64, error)
}

// ApprovalInboxService: bandeja central «Aprobaciones pendientes».
// Solo el administrador entra y decide (responsable de la decisión).
// La ruta ya bloquea con 403 auditado a cualquier otro rol; esta
// comprobación en el servicio es la segunda barrera si alguien llama
// el API directo o la ruta cambia. Contador no decide.
type ApprovalInboxService struct {
	Repo rec.Repository
}

func (s ApprovalInboxService) List(ctx context.Context, a Actor, category string, p shared.PageRequest) ([]rec.PendingApproval, int64, error) {
	if err := requireAdminDecision(a, "ver la bandeja de aprobaciones pendientes"); err != nil {
		return nil, 0, err
	}
	category = strings.ToLower(strings.TrimSpace(category))
	if !rec.ValidApprovalCategory(category) {
		return nil, 0, shared.Validation("la categoría debe ser extemporaneo, sin_fondos, gasto_pendiente, no_duplicado o reverso")
	}
	repo, ok := s.Repo.(approvalInboxRepo)
	if !ok || repo == nil {
		return nil, 0, shared.Validation("la bandeja de aprobaciones no está disponible en este servidor")
	}
	items, total, err := repo.ListPendingApprovalsPage(ctx, a.TenantID, category, p.Normalize())
	if err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []rec.PendingApproval{}
	}
	for i := range items {
		// Nadie aprueba lo suyo: la fila se ve, pero sin botones; la
		// decide otro administrador. El servicio de decisión también
		// lo bloquea aunque el front se manipule.
		items[i].CanDecide = items[i].RequestedBy == "" || items[i].RequestedBy != a.ID
		if items[i].CategoryLabel == "" {
			items[i].CategoryLabel = rec.ApprovalCategoryLabel(items[i].Category)
		}
		if len(items[i].Categories) == 0 && items[i].Category != "" {
			items[i].Categories = []string{items[i].Category}
		}
		items[i].Priority, items[i].PriorityReason, items[i].AgeDays = rec.PriorityForApproval(items[i], time.Now())
		items[i].BatchBlockReason = rec.BatchApprovalBlockReason(items[i])
		items[i].BatchEligible = items[i].BatchBlockReason == ""
	}
	return items, total, nil
}
