package reconciliation

import "time"

type Batch struct {
	ID                    string    `json:"id"`
	TenantID              string    `json:"tenant_id"`
	Folio                 string    `json:"folio"`
	PeriodYear            int       `json:"period_year"`
	PeriodMonth           int       `json:"period_month"`
	Status                string    `json:"status"`
	FundingSourceID       string    `json:"funding_source_id"`
	FundingSourceName     string    `json:"funding_source_name"`
	ExpectedTotalCents    int64     `json:"expected_total_cents"`
	DocumentsTotalCents   int64     `json:"documents_total_cents"`
	BankTotalCents        int64     `json:"bank_total_cents"`
	MatchedTotalCents     int64     `json:"matched_total_cents"`
	DifferenceCents       int64     `json:"difference_cents"`
	ParentBatchID         *string   `json:"parent_batch_id"`
	IsComplementary       bool      `json:"is_complementary"`
	CloseReason           string    `json:"close_reason"`
	OpeningBalanceCents   int64     `json:"opening_balance_cents"`
	StatementBalanceCents *int64    `json:"statement_balance_cents"` // saldo final del estado, si se captura
	CreatedAt             time.Time `json:"created_at"`
}
