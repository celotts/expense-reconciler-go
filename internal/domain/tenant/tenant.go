package tenant

import "time"

type Tenant struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	RFC                string    `json:"rfc"`
	ApprovalLimitCents int64     `json:"approval_limit_cents"` // arriba de esto exige aprobación; 0 = todo exige
	CreatedAt          time.Time `json:"created_at"`
}
