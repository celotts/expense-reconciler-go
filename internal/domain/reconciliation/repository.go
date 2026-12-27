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
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Type                string `json:"type"`
	BalanceCents        int64  `json:"balance_cents"`
	FixedFundCents      int64  `json:"fixed_fund_cents"`
	ComprobadoCents     int64  `json:"comprobado_cents"`
	PorComprobarCents   int64  `json:"por_comprobar_cents"`
	PorReponerCents     int64  `json:"por_reponer_cents"`
	ResponsibleName     string `json:"responsible_name,omitempty"`
	CreditLimitCents    int64  `json:"credit_limit_cents"`
	EntradasCents       int64  `json:"entradas_cents"`
	SinComprobanteCents int64  `json:"sin_comprobante_cents"`
	TransitoCents       int64  `json:"transito_cents"`
	DisponibleCents     int64  `json:"disponible_cents"`
	DiferenciaCents     int64  `json:"diferencia_cents"`
	PorReembolsarCents  int64  `json:"por_reembolsar_cents"`
}

// PeriodCloseRecount se ejecuta DENTRO de la transacción de cierre, con la
// fila del periodo bloqueada: recibe stats/fuentes/saldos previos
// recalculados en esa misma tx y devuelve los saldos a guardar. Si
// devuelve error (bloqueos nuevos, advertencias sin motivo), el cierre se
// aborta y no se guarda nada: nunca cierra con la foto vieja de pantalla.
type PeriodCloseRecount func(stats *PeriodStats, sources []PeriodBalance, prevBalances []PeriodBalance) ([]PeriodBalance, error)

// BatchCloseRecount se ejecuta DENTRO de la transacción de cierre del
// lote, con periodo (FOR SHARE) y lote (FOR UPDATE) bloqueados: recibe el
// lote y los conteos recalculados en esa tx. Error = no cierra.
type BatchCloseRecount func(batch *Batch, pendingDocs, pendingTxns, reviewDocs, approvalPending, extempPending int) error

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
	// Asigna lo que falta de cada comprobante. La asignación parcial
	// (allocated_cents por comprobante) va por la interfaz opcional
	// CreateMatchesAllocated del servicio de conciliación.
	CreateMatches(ctx context.Context, tenantID, actorID, txnID string, docIDs []string, kind string, scores map[string]int, explanations map[string]string) ([]Match, error)
	UnmatchedDocuments(ctx context.Context, tenantID, batchID string) ([]Document, error)
	UnmatchedTransactions(ctx context.Context, tenantID, batchID string) ([]BankTransaction, error)

	Dashboard(ctx context.Context, tenantID string) (*Dashboard, error)

	// Periodo contable mensual, cierre y saldos arrastrados.
	CreateAccountingPeriod(ctx context.Context, p *AccountingPeriod) error
	ListAccountingPeriods(ctx context.Context, tenantID string) ([]AccountingPeriod, error)
	GetAccountingPeriod(ctx context.Context, tenantID, id string) (*AccountingPeriod, error)
	GetAccountingPeriodByYearMonth(ctx context.Context, tenantID string, year, month int) (*AccountingPeriod, error)
	UpdateAccountingPeriodStatus(ctx context.Context, tenantID, id, status, reason, actorID string) error
	PeriodStats(ctx context.Context, tenantID string, year, month int) (*PeriodStats, error)
	PeriodSourceBalances(ctx context.Context, tenantID string, year, month int) ([]PeriodBalance, error)
	ListPeriodBalances(ctx context.Context, tenantID, periodID string) ([]PeriodBalance, error)
	// CloseAccountingPeriodTx cierra en una transacción: bloquea la fila,
	// guarda saldos finales, marca cerrado y abre el siguiente periodo con
	// saldos iniciales arrastrados. Devuelve el periodo siguiente.
	CloseAccountingPeriodTx(ctx context.Context, tenantID, periodID, actorID, reason string, balances []PeriodBalance, next *AccountingPeriod, nextOpening []PeriodBalance) (*AccountingPeriod, error)

	// Reversos trazables y cierre anual.
	CreatePeriodAdjustment(ctx context.Context, adj *PeriodAdjustment) error
	GetPeriodAdjustment(ctx context.Context, tenantID, id string) (*PeriodAdjustment, error)
	ListPeriodAdjustments(ctx context.Context, tenantID string, targetYear, targetMonth int) ([]PeriodAdjustment, error)
	UpdatePeriodAdjustmentApproval(ctx context.Context, tenantID, id, status, approverID, approverName, reason string) error
	ApprovedReversalCents(ctx context.Context, tenantID, documentID, originalAdjustmentID string) (int64, error)
	CreateAnnualClose(ctx context.Context, ac *AnnualClose) error
	GetAnnualClose(ctx context.Context, tenantID string, year int) (*AnnualClose, error)
}
