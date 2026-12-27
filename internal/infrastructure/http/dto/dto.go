package dto

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Device   string `json:"device"`
	MFACode  string `json:"mfa_code"`
}
type RegisterRequest struct {
	CompanyName string `json:"company_name"`
	RFC         string `json:"rfc"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	Password    string `json:"password"`
}
type FundingRequest struct {
	Name                string `json:"name"`
	Type                string `json:"type"`
	Bank                string `json:"bank"`
	Last4               string `json:"last4"`
	Currency            string `json:"currency"`
	OpeningBalanceCents int64  `json:"opening_balance_cents"`
	FixedFundCents      int64  `json:"fixed_fund_cents"`
	CreditLimitCents    int64  `json:"credit_limit_cents"`
	ResponsibleName     string `json:"responsible_name"`
	Active              *bool  `json:"active"`
}
type BatchRequest struct {
	FundingSourceID       string `json:"funding_source_id"`
	PeriodYear            int    `json:"period_year"`
	PeriodMonth           int    `json:"period_month"`
	ExpectedTotalCents    int64  `json:"expected_total_cents"`
	OpeningBalanceCents   *int64 `json:"opening_balance_cents"`
	StatementBalanceCents *int64 `json:"statement_balance_cents"`
}
type CloseRequest struct {
	Reason   string `json:"reason"`
	Override bool   `json:"override"`
}
type ReasonRequest struct {
	Reason string `json:"reason"`
}

// DocumentRequest: solo datos capturables del comprobante. El estado CFDI,
// deducible, IVA acreditable/no acreditable y complemento de pago los decide
// el servidor (lectura del original, SAT y reglas); si el cliente los manda,
// Decode los rechaza como campo no permitido.
type DocumentRequest struct {
	BatchID         string  `json:"batch_id"`
	FundingSourceID string  `json:"funding_source_id"`
	Kind            string  `json:"kind"`
	IssuerRFC       string  `json:"issuer_rfc"`
	IssuerName      string  `json:"issuer_name"`
	ReceiverRFC     string  `json:"receiver_rfc"`
	Folio           string  `json:"folio"`
	UUID            string  `json:"uuid"`
	IssuedAt        *string `json:"issued_at"`
	SubtotalCents   int64   `json:"subtotal_cents"`
	TaxCents        int64   `json:"tax_cents"`
	// Desglose capturable IVA/IEPS (lo que se leyó); cuánto acredita,
	// cuánto queda por acreditar y cuánto no, lo decide el servidor.
	IVACents          int64  `json:"iva_cents"`
	IEPSCents         int64  `json:"ieps_cents"`
	DiscountCents     int64  `json:"discount_cents"`
	TotalCents        int64  `json:"total_cents"`
	Currency          string `json:"currency"`
	Category          string `json:"category"`
	Description       string `json:"description"`
	PaymentForm       string `json:"payment_form"`
	PaymentMethod     string `json:"payment_method"`
	CFDIUse           string `json:"cfdi_use"`
	RetentionISRCents int64  `json:"retention_isr_cents"`
	RetentionIVACents int64  `json:"retention_iva_cents"`
	AccountingAccount string `json:"accounting_account"`
	CostCenter        string `json:"cost_center"`
	ResponsibleName   string `json:"responsible_name"`
	// Reason: motivo de la corrección; obligatorio si la edición es material
	// (monto, fecha, RFC, folio/UUID, origen, responsable...) y reabre la
	// aprobación. En captura manual se ignora.
	Reason string `json:"reason"`
}
type ApprovalRequest struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	// ExpectedTotalCents/ExpectedApprovalStatus: foto de lo que el
	// administrador vio al decidir. Si el comprobante cambió mientras
	// decidía (otra edición u otra decisión), el servidor responde 409 y
	// pide recargar en vez de decidir sobre datos distintos.
	ExpectedTotalCents     *int64 `json:"expected_total_cents"`
	ExpectedApprovalStatus string `json:"expected_approval_status"`
}

// BatchApprovalRequest: lote seguro. Solo ids, el total que el
// administrador vio y el motivo común; elegibilidad y decisión las
// revalida el servidor fila por fila. Sin campo decision: solo aprueba.
type BatchApprovalRequest struct {
	Reason string `json:"reason"`
	Items  []struct {
		DocumentID         string `json:"document_id"`
		ExpectedTotalCents *int64 `json:"expected_total_cents"`
	} `json:"items"`
}
type CompanyRequest struct {
	Name               string `json:"name"`
	RFC                string `json:"rfc"`
	ApprovalLimitCents *int64 `json:"approval_limit_cents"`
}
type TransactionRequest struct {
	BatchID      string `json:"batch_id"`
	TxnDate      string `json:"txn_date"`
	Description  string `json:"description"`
	Reference    string `json:"reference"`
	AmountCents  int64  `json:"amount_cents"`
	BalanceCents *int64 `json:"balance_cents"`
}
type TransactionStatusRequest struct {
	Status string `json:"status"`
}
type MatchRequest struct {
	DocumentIDs       []string `json:"document_ids"`
	BankTransactionID string   `json:"bank_transaction_id"`
	// Allocations: monto asignado por comprobante en centavos
	// (conciliación parcial N-a-1 / 1-a-N). Sin entrada = asignar lo
	// que falta del comprobante.
	Allocations map[string]int64 `json:"allocations,omitempty"`
}
type AutoMatchRequest struct {
	BatchID        string `json:"batch_id"`
	ToleranceCents *int64 `json:"tolerance_cents"`
	ToleranceDays  *int   `json:"tolerance_days"`
}
type CreateUserRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

// ProfileRequest: Mi perfil solo edita el nombre propio. Correo, rol y
// estado los decide el administrador (campos extra = 400 por Decode).
type ProfileRequest struct {
	Name string `json:"name"`
}

// UpdateUserRequest: edición del administrador. Punteros para distinguir
// "no viene" de un valor; active=false desactiva sin borrar historial.
type UpdateUserRequest struct {
	Name   *string `json:"name"`
	Role   *string `json:"role"`
	Active *bool   `json:"active"`
}

type PeriodRequest struct {
	PeriodYear  int `json:"period_year"`
	PeriodMonth int `json:"period_month"`
}
type AnnualCloseRequest struct {
	Year   int    `json:"year"`
	Reason string `json:"reason"`
}
type ReversalRequest struct {
	TargetYear  int   `json:"target_year"`
	TargetMonth int   `json:"target_month"`
	AmountCents int64 `json:"amount_cents"`
	// IVACents se acepta por compatibilidad pero se IGNORA: el IVA del
	// reverso lo deriva el servidor del IVA acreditable del comprobante.
	IVACents             int64  `json:"iva_cents"`
	Reason               string `json:"reason"`
	OriginalAdjustmentID string `json:"original_adjustment_id"`
}
