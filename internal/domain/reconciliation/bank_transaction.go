package reconciliation

import "time"

type BankTransaction struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	BatchID      string    `json:"batch_id"`
	StatementID  string    `json:"statement_id,omitempty"`
	Seq          int64     `json:"seq,omitempty"`
	StatementSeq int       `json:"statement_seq,omitempty"`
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

// BankStatement es el documento original del estado de cuenta en custodia:
// byte por byte con SHA-256, junto a lo que se leyó de él (totales del
// documento) y lo que quedó importado en BD, para comparar lado a lado.
type BankStatement struct {
	ID                    string    `json:"id"`
	TenantID              string    `json:"tenant_id"`
	BatchID               string    `json:"batch_id"`
	FileName              string    `json:"file_name"`
	Mime                  string    `json:"mime"`
	SizeBytes             int64     `json:"size_bytes"`
	SHA256                string    `json:"sha256"`
	StoragePath           string    `json:"-"`
	Status                string    `json:"status"` // importado | error
	ParsedCount           int       `json:"parsed_count"`
	ImportedCount         int       `json:"imported_count"`
	DuplicatesCount       int       `json:"duplicates_count"`
	ErrorsCount           int       `json:"errors_count"`
	CreditsCents          int64     `json:"credits_cents"`
	DebitsCents           int64     `json:"debits_cents"` // positivo: total de cargos/retiros
	NetCents              int64     `json:"net_cents"`
	OpeningBalanceCents   *int64    `json:"opening_balance_cents"`
	ClosingBalanceCents   *int64    `json:"closing_balance_cents"`
	BalanceDifferenceCents *int64   `json:"balance_difference_cents"`
	FirstTxnDate          string    `json:"first_txn_date,omitempty"`
	LastTxnDate           string    `json:"last_txn_date,omitempty"`
	// Agregados vivos de los movimientos ligados en BD (comparación).
	LinkedCount           int       `json:"linked_count"`
	LinkedCreditsCents    int64     `json:"linked_credits_cents"`
	LinkedDebitsCents     int64     `json:"linked_debits_cents"`
	LinkedNetCents        int64     `json:"linked_net_cents"`
	CreatedBy             string    `json:"created_by,omitempty"`
	CreatedByName         string    `json:"created_by_name,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
}
