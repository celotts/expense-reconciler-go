package reconciliation

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"expense-reconciler-go/internal/domain/shared"
)

var rfcRe = regexp.MustCompile(`^[A-ZÑ&]{3,4}[0-9]{6}[A-Z0-9]{3}$`)

func NormalizeRFC(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }
func ValidRFC(s string) bool       { return rfcRe.MatchString(NormalizeRFC(s)) }

// ArithmeticGate: subtotal + tax - discount must equal total within 1 cent.
// Returns "" when it passes, otherwise a Spanish reason.
func ArithmeticGate(subtotal, tax, discount, total int64) string {
	if subtotal == 0 && tax == 0 && discount == 0 {
		return ""
	}
	diff := (subtotal + tax - discount) - total
	if diff < 0 {
		diff = -diff
	}
	if diff <= 1 {
		return ""
	}
	return fmt.Sprintf("La aritmética no cuadra: subtotal %s + impuestos %s - descuento %s no es igual al total %s (diferencia de %s). Revisa la captura.",
		shared.Cents(subtotal), shared.Cents(tax), shared.Cents(discount), shared.Cents(total), shared.Cents(diff))
}

// ScoreMatch explains a candidate pairing. Amount is the dominant signal.
func ScoreMatch(doc Document, txn BankTransaction, toleranceCents int64, toleranceDays int) (int, string, bool) {
	amt := txn.AmountCents
	if amt < 0 {
		amt = -amt
	}
	diff := doc.TotalCents - amt
	if diff < 0 {
		diff = -diff
	}
	if diff > toleranceCents {
		return 0, "", false
	}
	score := 70
	reasons := []string{}
	if diff == 0 {
		reasons = append(reasons, "monto exacto")
	} else {
		score -= int(diff / 10)
		if score < 40 {
			score = 40
		}
		reasons = append(reasons, fmt.Sprintf("monto dentro de la tolerancia (diferencia de %s)", shared.Cents(diff)))
	}
	if doc.IssuedAt != nil && *doc.IssuedAt != "" {
		d1, e1 := time.Parse("2006-01-02", *doc.IssuedAt)
		d2, e2 := time.Parse("2006-01-02", txn.TxnDate)
		if e1 == nil && e2 == nil {
			days := int(d1.Sub(d2).Hours() / 24)
			if days < 0 {
				days = -days
			}
			if toleranceDays >= 0 && days > toleranceDays {
				return 0, "", false
			}
			if days <= 3 {
				score += 20
				reasons = append(reasons, fmt.Sprintf("fecha cercana (%d día(s) de diferencia)", days))
			} else {
				reasons = append(reasons, fmt.Sprintf("fecha con %d día(s) de diferencia", days))
			}
		}
	}
	hay := strings.ToUpper(txn.Description + " " + txn.Reference)
	for _, needle := range []string{doc.Folio, doc.IssuerRFC, doc.IssuerName} {
		if needle != "" && len(needle) >= 3 && strings.Contains(hay, strings.ToUpper(needle)) {
			score += 10
			reasons = append(reasons, "la descripción o referencia del banco menciona al comprobante")
			break
		}
	}
	if score > 100 {
		score = 100
	}
	return score, "Coincidencia por " + strings.Join(reasons, ", ") + ".", true
}

// CloseBlockers returns Spanish reasons a batch cannot close without override.
func CloseBlockers(b Batch, pendingDocs, pendingTxns, reviewDocs int) []string {
	var out []string
	if b.DifferenceCents != 0 {
		out = append(out, fmt.Sprintf("la diferencia es de %s y debe ser cero", shared.Cents(b.DifferenceCents)))
	}
	if pendingDocs > 0 {
		out = append(out, fmt.Sprintf("hay %d comprobante(s) sin conciliar", pendingDocs))
	}
	if pendingTxns > 0 {
		out = append(out, fmt.Sprintf("hay %d movimiento(s) del banco sin conciliar", pendingTxns))
	}
	if reviewDocs > 0 {
		out = append(out, fmt.Sprintf("hay %d comprobante(s) que requieren revisión", reviewDocs))
	}
	return out
}

// ArithmeticGateWithRetentions: subtotal + impuestos - descuento
// - retenciones ISR/IVA = total (CFDI con retenciones).
func ArithmeticGateWithRetentions(subtotal, tax, discount, retISR, retIVA, total int64) string {
	if subtotal == 0 && tax == 0 && discount == 0 && retISR == 0 && retIVA == 0 {
		return ""
	}
	diff := (subtotal + tax - discount - retISR - retIVA) - total
	if diff < 0 {
		diff = -diff
	}
	if diff <= 1 {
		return ""
	}
	return fmt.Sprintf("La aritmética no cuadra: subtotal %s + impuestos %s - descuento %s - retenciones %s no es igual al total %s (diferencia de %s). Revisa la captura.",
		shared.Cents(subtotal), shared.Cents(tax), shared.Cents(discount), shared.Cents(retISR+retIVA), shared.Cents(total), shared.Cents(diff))
}

// RequiresApprovalByPolicy: limit 0 means every expense needs approval.
func RequiresApprovalByPolicy(totalCents, limitCents int64) bool {
	if limitCents <= 0 {
		return totalCents > 0
	}
	return totalCents > limitCents
}

func ValidCFDIStatus(s string) bool {
	return s == "vigente" || s == "cancelado" || s == "desconocido" || s == "no_aplica" || s == "sin_verificar" || s == "no_encontrado" || s == ""
}
func ValidApprovalStatus(s string) bool {
	return s == "pendiente" || s == "aprobado" || s == "rechazado" || s == ""
}
