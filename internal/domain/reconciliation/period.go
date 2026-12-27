package reconciliation

import (
	"fmt"
	"strings"
	"time"
)

// Periodo contable mensual por empresa. Regla general para cualquier mes:
// un periodo cerrado es inmutable; un documento de otro periodo no lo
// reescribe, entra como ajuste extemporáneo aprobado en el periodo abierto
// donde se procesa, separado de los movimientos normales de ese periodo.
// Los saldos de balance se arrastran: inicial(N+1) = final(N). Los flujos
// del mes (gasto normal) empiezan en cero cada mes y el gasto acumulado
// del ejercicio se reinicia en enero (cierre anual, no mensual).
const (
	PeriodOpen     = "abierto"
	PeriodInReview = "en_revision"
	PeriodClosed   = "cerrado"
)

type AccountingPeriod struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenant_id"`
	PeriodYear   int        `json:"period_year"`
	PeriodMonth  int        `json:"period_month"`
	Period       string     `json:"period"`
	Label        string     `json:"label"`
	Status       string     `json:"status"`
	CloseReason  string     `json:"close_reason"`
	CloseVersion int        `json:"close_version"`
	ReopenCount  int        `json:"reopen_count"`
	OpenedBy     string     `json:"opened_by,omitempty"`
	ClosedBy     string     `json:"closed_by,omitempty"`
	ReopenedBy   string     `json:"reopened_by,omitempty"`
	OpenedAt     *time.Time `json:"opened_at"`
	ClosedAt     *time.Time `json:"closed_at"`
	ReopenedAt   *time.Time `json:"reopened_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

// PeriodBalance es una línea de saldo arrastrado. Fórmula única y auditable:
// closing = opening + movements + adjustments (centavos, con signo según la
// cuenta: banco/caja positivo es dinero disponible; proveedores/IVA por
// enterar positivo es obligación; tránsito conserva su signo).
type PeriodBalance struct {
	ID               string `json:"id,omitempty"`
	PeriodID         string `json:"period_id,omitempty"`
	TenantID         string `json:"tenant_id,omitempty"`
	AccountKey       string `json:"account_key"`
	AccountLabel     string `json:"account_label"`
	FundingSourceID  string `json:"funding_source_id,omitempty"`
	FundingName      string `json:"funding_name,omitempty"`
	Currency         string `json:"currency"`
	OpeningCents     int64  `json:"opening_cents"`
	MovementsCents   int64  `json:"movements_cents"`
	AdjustmentsCents int64  `json:"adjustments_cents"`
	ClosingCents     int64  `json:"closing_cents"`
	Note             string `json:"note,omitempty"`
}

func (b PeriodBalance) ComputedClosing() int64 {
	return b.OpeningCents + b.MovementsCents + b.AdjustmentsCents
}

// PeriodStats: agregados del periodo (todos los lotes de la empresa en ese
// año/mes, cualquier fuente). Lo calcula el repositorio; aquí solo se decide.
type PeriodStats struct {
	BatchesTotal              int   `json:"batches_total"`
	BatchesOpen               int   `json:"batches_open"`
	BatchesClosed             int   `json:"batches_closed"`
	DocumentsTotal            int   `json:"documents_total"`
	ApprovalPending           int   `json:"approval_pending"`
	ExtemporaneousPending     int   `json:"extemporaneous_pending"`
	ExtemporaneousApproved    int   `json:"extemporaneous_approved"`
	ExtemporaneousCents       int64 `json:"extemporaneous_cents"`
	ReviewDocs                int   `json:"review_docs"`
	Duplicates                int   `json:"duplicates"`
	DuplicateReviewPending    int   `json:"duplicate_review_pending"`
	UnmatchedDocs             int   `json:"unmatched_docs"`
	UnmatchedDocsCents        int64 `json:"unmatched_docs_cents"`
	UnmatchedTxns             int   `json:"unmatched_txns"`
	UnmatchedTxnsCents        int64 `json:"unmatched_txns_cents"`
	NormalDocsCents           int64 `json:"normal_docs_cents"`
	BankChargesCents          int64 `json:"bank_charges_cents"`
	BankCreditsCents          int64 `json:"bank_credits_cents"`
	MatchedCents              int64 `json:"matched_cents"`
	DifferenceCents           int64 `json:"difference_cents"`
	StatementDiffCents        int64 `json:"statement_difference_cents"`
	HasStatementDiff          bool  `json:"has_statement_difference"`
	PPDMissingComplement      int   `json:"ppd_missing_complement"`
	CFDICancelled             int   `json:"cfdi_cancelled"`
	NoDateOrFuture            int   `json:"no_date_or_future"`
	CreditableIVACents        int64 `json:"creditable_iva_cents"`
	PendingCreditableIVACents int64 `json:"pending_creditable_iva_cents"`
	NonCreditableIVACents     int64 `json:"non_creditable_iva_cents"`
	PayablesCents             int64 `json:"payables_cents"`
	ReversalPending           int   `json:"reversal_pending"`
	ReversalsCents            int64 `json:"reversals_cents"`
	ReversalIVACents          int64 `json:"reversal_iva_cents"`
}

type PeriodChecklistItem struct {
	Code     string `json:"code"`
	Severity string `json:"severity"` // bloqueo|advertencia|ok
	Message  string `json:"message"`
	Action   string `json:"action"`
	Count    int    `json:"count,omitempty"`
}

type PeriodCloseReport struct {
	Period         AccountingPeriod      `json:"period"`
	Stats          PeriodStats           `json:"stats"`
	Checklist      []PeriodChecklistItem `json:"checklist"`
	Blockers       []string              `json:"blockers"`
	Warnings       []string              `json:"warnings"`
	Balances       []PeriodBalance       `json:"balances"`
	CanClose       bool                  `json:"can_close"`
	CanCloseWithOK bool                  `json:"can_close_with_override"`
	NextPeriod     *AccountingPeriod     `json:"next_period,omitempty"`
	Explanation    string                `json:"explanation"`
}

func ValidPeriod(year, month int) bool {
	return year >= 2000 && year <= 2100 && month >= 1 && month <= 12
}

// NextPeriod / PrevPeriod: aritmética general de meses, sin casos por mes.
func NextPeriod(year, month int) (int, int) {
	if month == 12 {
		return year + 1, 1
	}
	return year, month + 1
}
func PrevPeriod(year, month int) (int, int) {
	if month == 1 {
		return year - 1, 12
	}
	return year, month - 1
}

// PeriodRelation clasifica cualquier documento contra cualquier periodo de
// procesamiento: anterior (extemporáneo), mismo, posterior o ejercicio
// anterior. Es la regla general; marzo/julio/noviembre son solo ejemplo.
func PeriodRelation(docYear, docMonth, procYear, procMonth int) string {
	if !validPeriod(docYear, docMonth) || !validPeriod(procYear, procMonth) {
		return "sin_periodo"
	}
	switch {
	case docYear < procYear:
		return "ejercicio_anterior"
	case periodIndex(docYear, docMonth) < periodIndex(procYear, procMonth):
		return "extemporaneo"
	case periodIndex(docYear, docMonth) > periodIndex(procYear, procMonth):
		return "periodo_posterior"
	default:
		return "mismo_periodo"
	}
}

// EvaluatePeriodClose decide bloqueos (nunca se saltan con override) y
// advertencias (contador cierra con motivo). Función pura.
func EvaluatePeriodClose(s PeriodStats) (items []PeriodChecklistItem, blockers, warnings []string) {
	add := func(code, sev, msg, action string, count int) {
		items = append(items, PeriodChecklistItem{Code: code, Severity: sev, Message: msg, Action: action, Count: count})
		if sev == "bloqueo" {
			blockers = append(blockers, msg)
		} else if sev == "advertencia" {
			warnings = append(warnings, msg)
		}
	}
	if s.BatchesTotal == 0 {
		add("SIN_LOTES", "advertencia", "El periodo no tiene lotes; se cierra en cero y los saldos se arrastran sin movimiento.", "Confirma que de verdad no hubo operación en el mes.", 0)
	}
	if s.BatchesOpen > 0 {
		add("LOTES_ABIERTOS", "bloqueo", fmt.Sprintf("Hay %d lote(s) sin cerrar en el periodo.", s.BatchesOpen), "Cierra cada lote o déjalo explicado; el periodo no cierra con lotes abiertos.", s.BatchesOpen)
	}
	if s.ApprovalPending > 0 {
		add("APROBACION_PENDIENTE", "bloqueo", fmt.Sprintf("Hay %d comprobante(s) con aprobación pendiente (%d extemporáneo(s)).", s.ApprovalPending, s.ExtemporaneousPending), "Solo el administrador aprueba o rechaza cada uno con motivo en «Aprobaciones pendientes»; el contador concilia y cierra, pero no decide. La aprobación pendiente no se salta.", s.ApprovalPending)
	}
	if s.ReviewDocs > 0 {
		add("REQUIERE_REVISION", "bloqueo", fmt.Sprintf("Hay %d comprobante(s) que requieren revisión (fecha, monto, aritmética o lectura).", s.ReviewDocs), "Corrige contra el original o rechaza con motivo antes de cerrar.", s.ReviewDocs)
	}
	if s.NoDateOrFuture > 0 {
		add("FECHA_INVALIDA", "bloqueo", fmt.Sprintf("Hay %d comprobante(s) sin fecha, con fecha inválida o futura.", s.NoDateOrFuture), "Captura la fecha impresa; sin fecha no se puede ubicar el periodo.", s.NoDateOrFuture)
	}
	if s.CFDICancelled > 0 {
		add("CFDI_CANCELADO", "bloqueo", fmt.Sprintf("Hay %d CFDI cancelado(s) contando en el periodo.", s.CFDICancelled), "Pide reexpedición o exclúyelo con decisión del administrador; un CFDI cancelado no comprueba gasto ni IVA.", s.CFDICancelled)
	}
	if s.ReversalPending > 0 {
		add("REVERSO_PENDIENTE", "bloqueo", fmt.Sprintf("Hay %d reverso(s) pendiente(s) de aprobación.", s.ReversalPending), "Solo el administrador aprueba o rechaza el reverso con motivo; el contador lo solicita, no lo decide. Un error sin decidir no se cierra.", s.ReversalPending)
	}
	if s.DuplicateReviewPending > 0 {
		add("NO_DUPLICADO_PENDIENTE", "bloqueo", fmt.Sprintf("Hay %d solicitud(es) de no duplicado pendiente(s) de decisión.", s.DuplicateReviewPending), "Solo el administrador aprueba o rechaza cada solicitud con motivo en Comprobantes > Ver duplicados; el contador puede solicitarla, no decidirla. Si se aprueba, el comprobante suma en este periodo y debe entrar antes de cerrar.", s.DuplicateReviewPending)
	}
	if s.Duplicates > 0 {
		add("DUPLICADOS_EXCLUIDOS", "ok", fmt.Sprintf("Hay %d duplicado(s) excluidos de los totales.", s.Duplicates), "Quedan enlazados al original; no suman dos veces.", s.Duplicates)
	}
	if s.ExtemporaneousApproved > 0 {
		add("AJUSTES_EXTEMPORANEOS", "ok", fmt.Sprintf("Hay %d ajuste(s) extemporáneo(s) aprobado(s) de periodos anteriores, separados del gasto normal del mes.", s.ExtemporaneousApproved), "Se reportan como ajuste en este periodo; los meses cerrados de origen no se modifican.", s.ExtemporaneousApproved)
	}
	if s.UnmatchedDocs > 0 || s.UnmatchedTxns > 0 {
		add("PARTIDAS_EN_TRANSITO", "advertencia", fmt.Sprintf("Quedan partidas en tránsito: %d comprobante(s) sin cargo y %d movimiento(s) sin comprobante.", s.UnmatchedDocs, s.UnmatchedTxns), "Se arrastran explicadas al mes siguiente; para cerrar así, el contador escribe el motivo.", s.UnmatchedDocs+s.UnmatchedTxns)
	}
	if s.DifferenceCents != 0 {
		add("DIFERENCIA", "advertencia", "La diferencia entre comprobantes y cargos del banco no es cero.", "Explica la diferencia (tránsito, faltante o duplicado) y cierra con motivo, o concilia antes de cerrar.", 0)
	}
	if s.HasStatementDiff && s.StatementDiffCents != 0 {
		add("DIFERENCIA_ESTADO", "advertencia", "El saldo calculado no cuadra con el saldo final del estado de cuenta capturado.", "Revisa partidas en tránsito o movimientos faltantes/duplicados; cerrar así exige motivo.", 0)
	}
	if s.PPDMissingComplement > 0 {
		add("PPD_SIN_COMPLEMENTO", "advertencia", fmt.Sprintf("Hay %d CFDI PPD sin complemento de pago.", s.PPDMissingComplement), "El IVA todavía no es acreditable; queda en proveedores por pagar y se da seguimiento al pago.", s.PPDMissingComplement)
	}
	if len(blockers) == 0 && len(warnings) == 0 {
		add("LISTO", "ok", "El periodo cuadra: sin pendientes, sin diferencias y sin aprobaciones por decidir.", "El contador puede cerrar y se abre el mes siguiente con los saldos arrastrados.", 0)
	}
	return items, blockers, warnings
}

// OpeningFromPrevious: saldo inicial del periodo siguiente por cuenta.
// El gasto acumulado del ejercicio se reinicia en enero; todo lo demás
// (banco, caja, proveedores, IVA, tránsito) se arrastra igual.
func OpeningFromPrevious(prev []PeriodBalance, nextYear, nextMonth int) []PeriodBalance {
	out := make([]PeriodBalance, 0, len(prev))
	for _, b := range prev {
		opening := b.ComputedClosing()
		note := "Saldo inicial arrastrado del cierre anterior."
		if b.AccountKey == "gastos_acumulados_ejercicio" && nextMonth == 1 {
			opening = 0
			note = "Cierre anual: el gasto acumulado del ejercicio anterior no se arrastra como gasto del nuevo ejercicio."
		}
		out = append(out, PeriodBalance{
			AccountKey: b.AccountKey, AccountLabel: b.AccountLabel,
			FundingSourceID: b.FundingSourceID, FundingName: b.FundingName,
			Currency: currencyOrMXN(b.Currency), OpeningCents: opening,
			ClosingCents: opening, Note: note,
		})
	}
	return out
}

func currencyOrMXN(c string) string {
	c = strings.ToUpper(strings.TrimSpace(c))
	if c == "" {
		return "MXN"
	}
	return c
}
