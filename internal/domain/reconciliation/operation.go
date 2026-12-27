package reconciliation

import (
	"strings"
	"time"
)

// OperationSnapshot es la foto de estado real de la empresa para el
// onboarding guiado y el resumen de operación. Solo conteos del tenant
// del token; nunca trae datos de otra empresa ni decide nada.
type OperationSnapshot struct {
	TenantName            string
	TenantRFC             string
	ApprovalLimitCents    int64
	ActiveAdmins          int
	ActiveContadores      int
	ActiveDigitalizadores int
	ActiveUsers           int
	ActiveFunding         int
	BankFunding           int
	CashFunding           int
	OpenBatches           int
	TotalBatches          int
	Documents             int
	DocumentsReview       int
	DocumentsDuplicate    int
	DocumentsMatched      int
	Transactions          int
	TransactionsUnmatched int
	BankStatements        int
	Matches               int
	OpenPeriods           int
	ClosedPeriods         int
	PendingApprovals      int
	PendingExtemporaneo   int
	PendingSinFondos      int
	PendingGasto          int
	PendingNoDuplicado    int
	PendingReverso        int
	PendingOver3Days      int
	PendingOver7Days      int
	PendingTotalCents     int64
	OldestPendingAt       *time.Time
	CatalogItems          int
	EFOSEntries           int
}

// PriorityForApproval ordena la cola del administrador sin cambiar quién
// decide: primero lo que bloquea dinero/cierre (sin fondos, reverso, no
// duplicado), luego lo viejo. Es solo orden de lectura; la decisión sigue
// siendo individual salvo el lote seguro de gastos por aprobar.
func PriorityForApproval(it PendingApproval, now time.Time) (priority, reason string, ageDays int) {
	if !it.CreatedAt.IsZero() && now.After(it.CreatedAt) {
		ageDays = int(now.Sub(it.CreatedAt).Hours() / 24)
	}
	cats := it.Categories
	if len(cats) == 0 && it.Category != "" {
		cats = []string{it.Category}
	}
	has := func(c string) bool {
		for _, x := range cats {
			if x == c {
				return true
			}
		}
		return false
	}
	switch {
	case has(ApprovalCategorySinFondos):
		return "alta", "Sin fondos: bloquea aprobar y cerrar hasta resolver el origen del dinero.", ageDays
	case has(ApprovalCategoryReverso):
		return "alta", "Reverso: corrige un periodo y bloquea el cierre limpio.", ageDays
	case has(ApprovalCategoryNoDuplicado):
		return "alta", "No es duplicado: mientras tanto el comprobante no suma.", ageDays
	case ageDays >= 7:
		return "alta", "Lleva 7 días o más esperando decisión.", ageDays
	case has(ApprovalCategoryExtemporaneo):
		return "media", "Extemporáneo: entra al periodo abierto solo si el administrador lo aprueba.", ageDays
	case ageDays >= 3:
		return "media", "Lleva 3 días o más esperando decisión.", ageDays
	default:
		return "baja", "Gasto por aprobar reciente, sin bloqueo especial.", ageDays
	}
}

// BatchApprovalBlockReason dice por qué una fila NO puede ir en lote
// seguro ("" = sí puede). Fail-closed: solo gasto_pendiente puro, que el
// administrador que consulta sí puede decidir (no es suyo). Extemporáneo,
// sin fondos, no duplicado y reverso siempre requieren decisión individual,
// viendo el original y con su motivo propio.
func BatchApprovalBlockReason(it PendingApproval) string {
	if !it.CanDecide {
		return "La solicitaste o capturaste tú; debe decidirla otro administrador y no se puede incluir en un lote."
	}
	cats := it.Categories
	if len(cats) == 0 && it.Category != "" {
		cats = []string{it.Category}
	}
	if len(cats) != 1 || cats[0] != ApprovalCategoryGasto {
		return "La aprobación por lote se limita a gastos simples, sin condiciones especiales. Este caso requiere decisión individual."
	}
	if strings.TrimSpace(it.DocumentID) == "" {
		return "No hay un comprobante asociado; revisa la fila y decide individualmente."
	}
	if it.TotalCents <= 0 {
		return "sin total capturado: corrígelo contra el original antes de aprobar"
	}
	return ""
}
