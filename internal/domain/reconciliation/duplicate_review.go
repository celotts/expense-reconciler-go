package reconciliation

import "time"

// Solicitud "no es duplicado": un falso positivo (dos compras legítimas
// iguales) se marca con motivo y lo decide solo el administrador, nunca quien solicitó.
// Mientras está pendiente o si se rechaza, el comprobante sigue duplicado
// y fuera de totales; al aprobarse regresa a la tabla principal sumando.
const (
	DuplicateReviewPending  = "pendiente"
	DuplicateReviewApproved = "aprobado"
	DuplicateReviewRejected = "rechazado"
)

type DuplicateReview struct {
	ID                 string     `json:"id"`
	TenantID           string     `json:"tenant_id"`
	DocumentID         string     `json:"document_id"`
	OriginalDocumentID string     `json:"original_document_id,omitempty"`
	Status             string     `json:"status"` // pendiente|aprobado|rechazado
	Reason             string     `json:"reason"`
	RequestedBy        string     `json:"requested_by,omitempty"`
	RequestedByName    string     `json:"requested_by_name"`
	DecidedBy          string     `json:"decided_by,omitempty"`
	DecidedByName      string     `json:"decided_by_name"`
	DecidedAt          *time.Time `json:"decided_at"`
	DecisionReason     string     `json:"decision_reason"`
	RestoredStatus     string     `json:"restored_status,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
}
