package reconciliation

import "time"

type BankTransaction struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	BatchID      string    `json:"batch_id"`
	TxnDate      string    `json:"txn_date"`
	Description  string    `json:"description"`
	Reference    string    `json:"reference"`
	AmountCents  int64     `json:"amount_cents"`
	BalanceCents *int64    `json:"balance_cents"`
	Status       string    `json:"status"`
	MatchedCents int64     `json:"matched_cents"`
	RowHash      string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}
