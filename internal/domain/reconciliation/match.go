package reconciliation

import "time"

type Match struct {
	ID                 string    `json:"id"`
	TenantID           string    `json:"tenant_id"`
	BatchID            string    `json:"batch_id"`
	DocumentID         string    `json:"document_id"`
	BankTransactionID  string    `json:"bank_transaction_id"`
	Kind               string    `json:"kind"`
	Score              int       `json:"score"`
	Explanation        string    `json:"explanation"`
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
}
