package reconciliation

import "time"

// Reverso / contra-asiento trazable. Nunca se borra ni se edita el
// documento original ni un mes cerrado: el error se corrige con un ajuste
// en el periodo abierto donde se detecta, aprobado por el administrador, nunca por quien lo creó, y su
// efecto entra en saldos de ese periodo y se arrastra al siguiente.
// Reverso total o parcial; reverso de reverso enlaza al ajuste original.
const (
	AdjustmentReversal           = "reverso"
	AdjustmentReversalOfReversal = "reverso_de_reverso"
	AdjustmentPending            = "pendiente"
	AdjustmentApproved           = "aprobado"
	AdjustmentRejected           = "rechazado"
)

type PeriodAdjustment struct {
	ID                   string     `json:"id"`
	TenantID             string     `json:"tenant_id"`
	DocumentID           string     `json:"document_id"`
	DocumentLabel        string     `json:"document_label,omitempty"`
	OriginalAdjustmentID string     `json:"original_adjustment_id,omitempty"`
	Kind                 string     `json:"kind"`
	Status               string     `json:"status"`
	OriginYear           int        `json:"origin_year"`
	OriginMonth          int        `json:"origin_month"`
	OriginPeriod         string     `json:"origin_period"`
	TargetYear           int        `json:"target_year"`
	TargetMonth          int        `json:"target_month"`
	TargetPeriod         string     `json:"target_period"`
	AmountCents          int64      `json:"amount_cents"`
	IVACents             int64      `json:"iva_cents"`
	Reason               string     `json:"reason"`
	Effect               string     `json:"effect"`
	CreatedBy            string     `json:"created_by,omitempty"`
	CreatedByName        string     `json:"created_by_name"`
	ApprovedBy           string     `json:"approved_by,omitempty"`
	ApprovedByName       string     `json:"approved_by_name"`
	ApprovedAt           *time.Time `json:"approved_at"`
	ApprovalReason       string     `json:"approval_reason"`
	CreatedAt            time.Time  `json:"created_at"`
}

// SignedEffectCents: un reverso resta gasto; un reverso de reverso lo
// vuelve a sumar. Así el saldo arrastrado queda correcto sin tocar el
// mes de origen.
func (a PeriodAdjustment) SignedEffectCents() int64 {
	if a.Kind == AdjustmentReversalOfReversal {
		return a.AmountCents
	}
	return -a.AmountCents
}

type AnnualClose struct {
	ID           string            `json:"id"`
	TenantID     string            `json:"tenant_id"`
	Year         int               `json:"year"`
	Status       string            `json:"status"`
	Reason       string            `json:"reason"`
	ClosedBy     string            `json:"closed_by,omitempty"`
	ClosedByName string            `json:"closed_by_name"`
	ClosedAt     *time.Time        `json:"closed_at"`
	CreatedAt    time.Time         `json:"created_at"`
	NextPeriod   *AccountingPeriod `json:"next_period,omitempty"`
	Balances     []PeriodBalance   `json:"balances,omitempty"`
	Explanation  string            `json:"explanation,omitempty"`
}
