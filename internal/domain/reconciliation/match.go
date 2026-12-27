package reconciliation

import "time"

type Match struct {
	ID                string `json:"id"`
	TenantID          string `json:"tenant_id"`
	BatchID           string `json:"batch_id"`
	DocumentID        string `json:"document_id"`
	BankTransactionID string `json:"bank_transaction_id"`
	Kind              string `json:"kind"`
	Score             int    `json:"score"`
	Explanation       string `json:"explanation"`
	// AllocatedCents: parte del comprobante asignada a este movimiento
	// (conciliación N-a-1 / 1-a-N). La suma por comprobante nunca supera
	// su total y la suma por movimiento nunca supera el cargo.
	AllocatedCents     int64     `json:"allocated_cents"`
	DocumentTotalCents int64     `json:"document_total_cents"`
	BankDescription    string    `json:"bank_description"`
	CreatedAt          time.Time `json:"created_at"`
}

type Suggestion struct {
	DocumentID         string `json:"document_id"`
	BankTransactionID  string `json:"bank_transaction_id"`
	Score              int    `json:"score"`
	Explanation        string `json:"explanation"`
	DocumentTotalCents int64  `json:"document_total_cents"`
	BankAmountCents    int64  `json:"bank_amount_cents"`
	// AllocatedCents sugerido: el menor entre lo que falta del
	// comprobante y lo que falta del movimiento.
	AllocatedCents int64 `json:"allocated_cents"`
	RemainingCents int64 `json:"remaining_cents"`
}
