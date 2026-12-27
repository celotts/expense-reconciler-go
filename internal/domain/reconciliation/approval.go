package reconciliation

import "time"

// Categorías de la bandeja «Aprobaciones pendientes». La decisión es solo
// del administrador (responsable de la decisión); contador, aprobador,
// digitalizador y lectura no deciden. Nadie decide lo suyo: si el único
// administrador lo creó/solicitó, decide otro administrador.
const (
	ApprovalCategoryExtemporaneo = "extemporaneo"
	ApprovalCategorySinFondos    = "sin_fondos"
	ApprovalCategoryGasto        = "gasto_pendiente"
	ApprovalCategoryNoDuplicado  = "no_duplicado"
	ApprovalCategoryReverso      = "reverso"
)

// PendingApproval es una fila de la bandeja: un gasto pendiente
// (extemporáneo, sin fondos o por política), una solicitud «no es
// duplicado» o un reverso. ID es el id sobre el que se decide: el
// comprobante en gastos/no duplicado y el ajuste en reversos.
type PendingApproval struct {
	ID              string    `json:"id"`
	Category        string    `json:"category"`
	CategoryLabel   string    `json:"category_label"`
	Categories      []string  `json:"categories"`
	DocumentID      string    `json:"document_id"`
	Title           string    `json:"title"`
	IssuerName      string    `json:"issuer_name"`
	Folio           string    `json:"folio"`
	TotalCents      int64     `json:"total_cents"`
	Currency        string    `json:"currency"`
	Reason          string    `json:"reason"`
	RequestedBy     string    `json:"requested_by,omitempty"`
	RequestedByName string    `json:"requested_by_name"`
	CreatedAt       time.Time `json:"created_at"`
	// CanDecide lo fija el backend para el administrador que consulta:
	// false si él mismo lo creó/solicitó (nadie aprueba lo suyo).
	CanDecide bool `json:"can_decide"`
	// Prioridad de lectura de la cola (alta|media|baja) y su motivo en
	// español; no cambia quién decide. AgeDays = días esperando.
	Priority       string `json:"priority"`
	PriorityReason string `json:"priority_reason"`
	AgeDays        int    `json:"age_days"`
	// BatchEligible: solo gasto_pendiente puro ajeno entra en lote
	// seguro; BatchBlockReason explica el no en español.
	BatchEligible    bool   `json:"batch_eligible"`
	BatchBlockReason string `json:"batch_block_reason,omitempty"`
}

func ApprovalCategoryLabel(category string) string {
	switch category {
	case ApprovalCategoryExtemporaneo:
		return "Extemporáneo"
	case ApprovalCategorySinFondos:
		return "Sin fondos"
	case ApprovalCategoryNoDuplicado:
		return "No es duplicado"
	case ApprovalCategoryReverso:
		return "Reverso"
	default:
		return "Gasto por aprobar"
	}
}

func ValidApprovalCategory(category string) bool {
	switch category {
	case "", ApprovalCategoryExtemporaneo, ApprovalCategorySinFondos,
		ApprovalCategoryGasto, ApprovalCategoryNoDuplicado, ApprovalCategoryReverso:
		return true
	}
	return false
}
