package reconciliation

import "time"

type Document struct {
	ID                     string  `json:"id"`
	TenantID               string  `json:"tenant_id"`
	BatchID                string  `json:"batch_id"`
	FundingSourceID        string  `json:"funding_source_id"`
	FundingSourceName      string  `json:"funding_source_name,omitempty"`
	FundingType            string  `json:"funding_type,omitempty"`
	FundingResponsibleName string  `json:"funding_responsible_name,omitempty"`
	Kind                   string  `json:"kind"`
	Status                 string  `json:"status"`
	IssuerRFC              string  `json:"issuer_rfc"`
	IssuerName             string  `json:"issuer_name"`
	ReceiverRFC            string  `json:"receiver_rfc"`
	Folio                  string  `json:"folio"`
	UUID                   string  `json:"uuid"`
	IssuedAt               *string `json:"issued_at"`
	SubtotalCents          int64   `json:"subtotal_cents"`
	TaxCents               int64   `json:"tax_cents"`
	DiscountCents          int64   `json:"discount_cents"`
	TotalCents             int64   `json:"total_cents"`
	Currency               string  `json:"currency"`
	Category               string  `json:"category"`
	Description            string  `json:"description"`
	FileName               string  `json:"file_name"`
	Mime                   string  `json:"mime"`
	SizeBytes              int64   `json:"size_bytes"`
	SHA256                 string  `json:"sha256"`
	HasOriginal            bool    `json:"has_original"`
	StoragePath            string  `json:"-"`
	ExtractionStatus       string  `json:"extraction_status"`
	ReviewReason           string  `json:"review_reason"`
	DuplicateOf            *string `json:"duplicate_of"`
	CreatedBy              string  `json:"created_by,omitempty"`
	// Fase 1 contable mexicana
	PaymentForm           string     `json:"payment_form"`
	PaymentMethod         string     `json:"payment_method"` // PUE | PPD | ""
	CFDIUse               string     `json:"cfdi_use"`
	CFDIStatus            string     `json:"cfdi_status"` // vigente|cancelado|desconocido|no_aplica
	HasPaymentComplement  bool       `json:"has_payment_complement"`
	MissingComplement     bool       `json:"missing_complement"`
	RetentionISRCents     int64      `json:"retention_isr_cents"`
	RetentionIVACents     int64      `json:"retention_iva_cents"`
	AccountingAccount     string     `json:"accounting_account"`
	CostCenter            string     `json:"cost_center"`
	Deductible            *bool      `json:"deductible"`
	DeductibleReason      string     `json:"deductible_reason"`
	CreditableIVACents    int64      `json:"creditable_iva_cents"`
	NonCreditableIVACents int64      `json:"non_creditable_iva_cents"`
	ResponsibleName       string     `json:"responsible_name"`
	ApprovalStatus        string     `json:"approval_status"` // pendiente|aprobado|rechazado
	RequiresApproval      bool       `json:"requires_approval"`
	ApproverID            string     `json:"approver_id,omitempty"`
	ApproverName          string     `json:"approver_name"`
	ApprovedAt            *time.Time `json:"approved_at"`
	ApprovalReason        string     `json:"approval_reason"`
	SATCheckedAt          *time.Time `json:"sat_checked_at,omitempty"`
	SATMessage            string     `json:"sat_message,omitempty"`
	// Cadena de custodia (expense-reconciler)
	Origin                string     `json:"origin"` // foto|pdf|cfdi|manual
	SpotCheckRequired     bool       `json:"spot_check_required"`
	SpotCheckedBy         string     `json:"spot_checked_by,omitempty"`
	SpotCheckedByName     string     `json:"spot_checked_by_name"`
	SpotCheckedAt         *time.Time `json:"spot_checked_at"`
	SpotCheckVerdict      string     `json:"spot_check_verdict"` // correcto|incorrecto|""
	Extemporaneous        bool       `json:"extemporaneous"`
	AccountingPeriodYear  int        `json:"accounting_period_year"`
	AccountingPeriodMonth int        `json:"accounting_period_month"`
	// No persistidos: duplicate_count (duplicados ligados a este original,
	// mismo tenant), hallazgos calculados al leer y datos del lote.
	DuplicateCount int `json:"duplicate_count"`
	// Última solicitud "no es duplicado" (pendiente/aprobada/rechazada).
	DuplicateReview *DuplicateReview `json:"duplicate_review,omitempty"`
	// DuplicateExempt: ya se aprobó que no es duplicado; finalize no lo
	// vuelve a marcar contra el mismo original. No se persiste.
	DuplicateExempt  bool      `json:"-"`
	Findings         []Finding `json:"findings,omitempty"`
	BatchFolio       string    `json:"batch_folio,omitempty"`
	BatchPeriodYear  int       `json:"batch_period_year,omitempty"`
	BatchPeriodMonth int       `json:"batch_period_month,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

func ValidKind(k string) bool {
	return k == "cfdi" || k == "ticket" || k == "factura" || k == "manual"
}
