package reconciliation

import (
	"errors"
	"strings"
	"time"
)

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
	// TaxCents es el total de impuestos trasladados (IVA + IEPS), se
	// conserva por compatibilidad; el desglose manda: IVACents e
	// IEPSCents. Solo el IVA puede ser acreditable; el IEPS es gasto.
	TaxCents         int64   `json:"tax_cents"`
	IVACents         int64   `json:"iva_cents"`
	IEPSCents        int64   `json:"ieps_cents"`
	DiscountCents    int64   `json:"discount_cents"`
	TotalCents       int64   `json:"total_cents"`
	Currency         string  `json:"currency"`
	Category         string  `json:"category"`
	Description      string  `json:"description"`
	FileName         string  `json:"file_name"`
	Mime             string  `json:"mime"`
	SizeBytes        int64   `json:"size_bytes"`
	SHA256           string  `json:"sha256"`
	HasOriginal      bool    `json:"has_original"`
	StoragePath      string  `json:"-"`
	ExtractionStatus string  `json:"extraction_status"`
	ReviewReason     string  `json:"review_reason"`
	DuplicateOf      *string `json:"duplicate_of"`
	CreatedBy        string  `json:"created_by,omitempty"`
	// Fase 1 contable mexicana
	PaymentForm   string `json:"payment_form"`
	PaymentMethod string `json:"payment_method"` // PUE | PPD | ""
	CFDIUse       string `json:"cfdi_use"`
	CFDIStatus    string `json:"cfdi_status"` // vigente|cancelado|desconocido|no_aplica|sin_verificar|no_encontrado
	// TipoDeComprobante y relacionados tal como vienen en el XML:
	// solo I es gasto de compra; E/P/N/T nunca suman como gasto.
	CFDIType         string   `json:"cfdi_type,omitempty"` // I|E|P|N|T|""
	CFDIRelationType string   `json:"cfdi_relation_type,omitempty"`
	RelatedUUIDs     []string `json:"related_uuids,omitempty"`
	// Procedencia y foto cruda de la lectura (IA/PDF/XML/manual) antes
	// de cualquier corrección humana: la corrección va en auditoría y
	// nunca pisa esta foto ni el original en custodia.
	ExtractionProvenance  string `json:"extraction_provenance,omitempty"`
	ExtractionRawSnapshot string `json:"extraction_raw_snapshot,omitempty"`
	HasPaymentComplement  bool   `json:"has_payment_complement"`
	MissingComplement     bool   `json:"missing_complement"`
	// PaymentComplementUUID: UUID del REP que cubre este PPD, si se conoce.
	PaymentComplementUUID string `json:"payment_complement_uuid,omitempty"`
	RetentionISRCents     int64  `json:"retention_isr_cents"`
	RetentionIVACents     int64  `json:"retention_iva_cents"`
	AccountingAccount     string `json:"accounting_account"`
	CostCenter            string `json:"cost_center"`
	Deductible            *bool  `json:"deductible"`
	DeductibleReason      string `json:"deductible_reason"`
	// IVA acreditable / no acreditable / por acreditar: los calcula SOLO
	// el servidor (ApplyServerTaxRules); lo que mande el cliente se ignora.
	// PendingCreditableIVACents es el IVA por acreditar de un PPD sin REP:
	// todavía no acredita, pero tampoco es gasto definitivo.
	CreditableIVACents        int64      `json:"creditable_iva_cents"`
	NonCreditableIVACents     int64      `json:"non_creditable_iva_cents"`
	PendingCreditableIVACents int64      `json:"pending_creditable_iva_cents"`
	ResponsibleName           string     `json:"responsible_name"`
	ApprovalStatus            string     `json:"approval_status"` // pendiente|aprobado|rechazado
	RequiresApproval          bool       `json:"requires_approval"`
	ApproverID                string     `json:"approver_id,omitempty"`
	ApproverName              string     `json:"approver_name"`
	ApprovedAt                *time.Time `json:"approved_at"`
	ApprovalReason            string     `json:"approval_reason"`
	SATCheckedAt              *time.Time `json:"sat_checked_at,omitempty"`
	SATMessage                string     `json:"sat_message,omitempty"`
	// Sello CFDI verificado criptográficamente (cadena original +
	// certificado) y revisión 69-B/EFOS del emisor. sin_verificar nunca
	// equivale a válido/limpio.
	CFDISealStatus  string     `json:"cfdi_seal_status,omitempty"`
	CFDISealMessage string     `json:"cfdi_seal_message,omitempty"`
	EFOSStatus      string     `json:"efos_status,omitempty"`
	EFOSMessage     string     `json:"efos_message,omitempty"`
	EFOSCheckedAt   *time.Time `json:"efos_checked_at,omitempty"`
	// Asignación de conciliación (no persistidos en documents): cuánto
	// del total ya se asignó a movimientos y cuánto falta.
	MatchedCents   int64 `json:"matched_cents"`
	RemainingCents int64 `json:"remaining_cents"`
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

// Estados CFDI/SAT persistibles (espejo del CHECK de la migración 000018).
const (
	CFDIStatusVigente      = "vigente"
	CFDIStatusCancelado    = "cancelado"
	CFDIStatusDesconocido  = "desconocido"
	CFDIStatusNoAplica     = "no_aplica"
	CFDIStatusSinVerificar = "sin_verificar"
	CFDIStatusNoEncontrado = "no_encontrado"
)

// ErrDuplicateCFDIUUID: ya existe en la empresa un comprobante no duplicado
// con ese UUID de CFDI (índice único parcial, migración 000018). Quien
// ingiere decide: marcar el nuevo como duplicado visible o devolver el
// existente; nunca insertar un segundo original en silencio.
var ErrDuplicateCFDIUUID = errors.New("ya existe un comprobante con ese UUID de CFDI en la empresa")

// NormalizeCFDIStatus deja el estado en un valor persistible. Un valor
// desconocido no se guarda crudo (rompería el CHECK): queda sin_verificar
// si hay UUID y no_aplica si no lo hay. Vacío se respeta vacío para que
// ingestion aplique su defecto (desconocido/no_aplica).
func NormalizeCFDIStatus(status, uuid string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "":
		return ""
	case CFDIStatusVigente, CFDIStatusCancelado, CFDIStatusDesconocido,
		CFDIStatusNoAplica, CFDIStatusSinVerificar, CFDIStatusNoEncontrado:
		return strings.ToLower(strings.TrimSpace(status))
	default:
		if strings.TrimSpace(uuid) != "" {
			return CFDIStatusSinVerificar
		}
		return CFDIStatusNoAplica
	}
}

func (d Document) IsCancelled() bool {
	return strings.EqualFold(strings.TrimSpace(d.CFDIStatus), CFDIStatusCancelado)
}

// IsPPDWithoutREP: pago en parcialidades/diferido sin complemento de pago.
// Sin REP el IVA no se acredita todavía (queda por acreditar).
func (d Document) IsPPDWithoutREP() bool {
	return strings.EqualFold(strings.TrimSpace(d.PaymentMethod), "PPD") && !d.HasPaymentComplement
}

// NormalizeTaxSplit separa IVA/IEPS conservando TaxCents como total.
// Legado: si no hay desglose y TaxCents > 0, ese impuesto era IVA (así se
// calculaba el acreditable antes de 000018). Si hay desglose, manda el
// desglose y TaxCents se recalcula en servidor, no se confía en el cliente.
func (d *Document) NormalizeTaxSplit() {
	if d.IVACents < 0 {
		d.IVACents = 0
	}
	if d.IEPSCents < 0 {
		d.IEPSCents = 0
	}
	if d.IVACents == 0 && d.IEPSCents == 0 {
		if d.TaxCents > 0 && d.ExtractionProvenance == "" {
			// Solo legado sin procedencia: ese impuesto era IVA. Una
			// lectura nueva sin desglose (IA que solo vio el total de
			// impuestos) NO se convierte en IVA acreditable: queda sin
			// desglose, en revisión, y nada acredita hasta corregirlo.
			d.IVACents = d.TaxCents
		} else if d.TaxCents <= 0 {
			d.TaxCents = 0
		}
		return
	}
	d.TaxCents = d.IVACents + d.IEPSCents
}

// ApplyServerTaxRules es la ÚNICA fuente del IVA acreditable. Ignora
// CreditableIVACents/NonCreditableIVACents/PendingCreditableIVACents que
// traiga el documento (vengan del cliente, de la IA o de un dato viejo) y
// los recalcula desde IVACents + deducible + estado SAT + PPD/REP:
//
//   - Cancelado o no encontrado ante el SAT, o no deducible (incluye
//     deducible sin clasificar): nada acredita; el IVA es no acreditable.
//   - Deducible PPD sin REP: nada acredita todavía; el IVA queda por
//     acreditar (PendingCreditableIVACents), no como gasto.
//   - Deducible PUE, o PPD con REP: acredita todo el IVA.
//
// El IEPS nunca acredita ni entra en estas tres bolsas: es gasto.
// Limitación conocida: no hay acreditamiento parcial/proporcional; es
// todo o nada según Deductible, que clasifica el contador en servidor.
func (d *Document) ApplyServerTaxRules() {
	d.NormalizeTaxSplit()
	d.PaymentMethod = strings.ToUpper(strings.TrimSpace(d.PaymentMethod))
	d.MissingComplement = d.IsPPDWithoutREP()
	d.CreditableIVACents, d.NonCreditableIVACents, d.PendingCreditableIVACents = 0, 0, 0
	deductible := d.Deductible != nil && *d.Deductible
	status := NormalizeCFDIStatus(d.CFDIStatus, d.UUID)
	cfdiType := strings.ToUpper(strings.TrimSpace(d.CFDIType))
	if !deductible || status == CFDIStatusCancelado || status == CFDIStatusNoEncontrado || (cfdiType != "" && cfdiType != "I") ||
		NormalizeSealStatus(d.CFDISealStatus) == SealInvalido ||
		NormalizeEFOSStatus(d.EFOSStatus) == EFOSDefinitivo ||
		NormalizeEFOSStatus(d.EFOSStatus) == EFOSPresunto {
		d.NonCreditableIVACents = d.IVACents
		return
	}
	if d.MissingComplement {
		d.PendingCreditableIVACents = d.IVACents
		return
	}
	d.CreditableIVACents = d.IVACents
}

// CountsInTotal es la definición única de comprobante que suma en totales,
// tablero, conciliación, exportación y póliza: validado/conciliado, no
// rechazado, extemporáneo solo aprobado y NUNCA cancelado ante el SAT.
// El cancelado sigue visible en listados con su hallazgo; solo no cuenta.
// Espejo SQL en postgres (reconciliation_repo.go, board_repo.go y
// period_repo.go): si esta regla cambia, cambian juntos.
func (d Document) CountsInTotal() bool {
	if d.IsCancelled() {
		return false
	}
	if t := strings.ToUpper(strings.TrimSpace(d.CFDIType)); t != "" && t != "I" {
		return false // egreso/pago/nómina/traslado no es gasto de compra
	}
	if d.Status != "validado" && d.Status != "conciliado" {
		return false
	}
	if d.ApprovalStatus == "rechazado" {
		return false
	}
	if d.Extemporaneous && d.ApprovalStatus == "pendiente" {
		return false
	}
	return true
}

// ExclusionReason explica en español por qué no cuenta ("" si sí cuenta).
// Lo usan el manifiesto de exportación y la póliza: ningún excluido
// desaparece sin motivo.
func (d Document) ExclusionReason() string {
	if d.CountsInTotal() {
		return ""
	}
	switch {
	case d.IsCancelled():
		return "CFDI cancelado ante el SAT: visible, fuera de totales, conciliación, exportación contable y póliza"
	case strings.ToUpper(strings.TrimSpace(d.CFDIType)) != "" && strings.ToUpper(strings.TrimSpace(d.CFDIType)) != "I":
		return "CFDI tipo " + strings.ToUpper(strings.TrimSpace(d.CFDIType)) + " (egreso/pago/nómina/traslado): no es gasto de compra, fuera de totales"
	case d.Status == "duplicado" || d.DuplicateOf != nil:
		return "duplicado de otro comprobante"
	case d.ApprovalStatus == "rechazado":
		return "rechazado en aprobación"
	case d.Extemporaneous && d.ApprovalStatus == "pendiente":
		return "extemporáneo pendiente de aprobación del administrador"
	case d.Status == "requiere_revision":
		return "requiere revisión"
	case d.Status == "pendiente":
		return "pendiente de procesar"
	default:
		return "estado " + d.Status + " no suma en totales"
	}
}
