package reconciliation

import "context"

type Dashboard struct {
	PorConciliar         int              `json:"por_conciliar"`
	AprobacionPendiente  int              `json:"aprobacion_pendiente"`
	FaltaComplemento     int              `json:"falta_complemento"`
	Conciliados          int              `json:"conciliados"`
	PorcentajeConciliado float64          `json:"porcentaje_conciliado"`
	DiferenciasCents     int64            `json:"diferencias_cents"`
	Duplicados           int              `json:"duplicados"`
	RequiereRevision     int              `json:"requiere_revision"`
	SaldosPorFuente      []FundingBalance `json:"saldos_por_fuente"`
	LotesAbiertos        int              `json:"lotes_abiertos"`
	TotalComprobantes    int64            `json:"total_comprobantes_cents"`
	TotalBanco           int64            `json:"total_banco_cents"`
}
type FundingBalance struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Type              string `json:"type"`
	BalanceCents      int64  `json:"balance_cents"`
	FixedFundCents    int64  `json:"fixed_fund_cents"`
	ComprobadoCents   int64  `json:"comprobado_cents"`
	PorComprobarCents int64  `json:"por_comprobar_cents"`
	PorReponerCents   int64  `json:"por_reponer_cents"`
}

type Repository interface {
	CreateFunding(ctx context.Context, f *FundingSource) error
	ListFunding(ctx context.Context, tenantID string) ([]FundingSource, error)
	GetFunding(ctx context.Context, tenantID, id string) (*FundingSource, error)
	UpdateFunding(ctx context.Context, f *FundingSource) error

	CreateBatch(ctx context.Context, b *Batch) error
	ListBatches(ctx context.Context, tenantID string) ([]Batch, error)
	GetBatch(ctx context.Context, tenantID, id string) (*Batch, error)
	UpdateBatchStatus(ctx context.Context, tenantID, id, status, closeReason string) error
	NextFolioSeq(ctx context.Context, tenantID string, year, month int) (int, error)
	BatchPendingCounts(ctx context.Context, tenantID, batchID string) (pendingDocs, pendingTxns, reviewDocs int, err error)

	CreateDocument(ctx context.Context, d *Document) error
	GetDocument(ctx context.Context, tenantID, id string) (*Document, error)
	ListDocuments(ctx context.Context, tenantID, batchID, status, q string) ([]Document, error)
	UpdateDocument(ctx context.Context, d *Document) error
	FindDuplicateContent(ctx context.Context, d *Document) (*Document, error)
	FindBySHA256(ctx context.Context, tenantID, sha string) (*Document, error)

	CreateTransaction(ctx context.Context, t *BankTransaction) error
	GetTransaction(ctx context.Context, tenantID, id string) (*BankTransaction, error)
	ListTransactions(ctx context.Context, tenantID, batchID, status string) ([]BankTransaction, error)
	UpdateTransactionStatus(ctx context.Context, tenantID, id, status string) error
	TransactionRowExists(ctx context.Context, tenantID, batchID, rowHash string) (bool, error)

	ListMatches(ctx context.Context, tenantID, batchID string) ([]Match, error)
	GetMatch(ctx context.Context, tenantID, id string) (*Match, error)
	DeleteMatch(ctx context.Context, tenantID, id string) (*Match, error)
	// CreateMatches is transactional with row locks; kind/score/explanation per document id.
	CreateMatches(ctx context.Context, tenantID, actorID, txnID string, docIDs []string, kind string, scores map[string]int, explanations map[string]string) ([]Match, error)
	UnmatchedDocuments(ctx context.Context, tenantID, batchID string) ([]Document, error)
	UnmatchedTransactions(ctx context.Context, tenantID, batchID string) ([]BankTransaction, error)

	Dashboard(ctx context.Context, tenantID string) (*Dashboard, error)
}
