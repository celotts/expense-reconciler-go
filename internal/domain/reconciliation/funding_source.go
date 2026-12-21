package reconciliation

import (
	"fmt"
	"strings"
	"time"
)

// FundingSource es el origen del dinero. Los saldos vivos se derivan en el
// backend desde movimientos y comprobantes asignados; nunca se capturan a
// mano salvo saldo inicial, fondo fijo o límite.
type FundingSource struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	Name                string `json:"name"`
	Type                string `json:"type"` // banco|caja_chica|tarjeta|efectivo_empleado|anticipo
	Bank                string `json:"bank"`
	Last4               string `json:"last4"`
	Currency            string `json:"currency"`
	OpeningBalanceCents int64  `json:"opening_balance_cents"`
	FixedFundCents      int64  `json:"fixed_fund_cents"`
	CreditLimitCents    int64  `json:"credit_limit_cents"`
	ResponsibleName     string `json:"responsible_name"`
	// Agregados que llena el repositorio.
	EntradasCents           int64 `json:"entradas_cents"`
	CargosCents             int64 `json:"cargos_cents"`
	MatchedCents            int64 `json:"matched_cents"`
	SinCargoCents           int64 `json:"sin_cargo_cents"`
	ComprobadoCents         int64 `json:"comprobado_cents"`
	ComprobadoAprobadoCents int64 `json:"comprobado_aprobado_cents"`
	PorComprobarCents       int64 `json:"por_comprobar_cents"`
	// Derivados por ComputeLiveBalances.
	BalanceCents        int64     `json:"balance_cents"`
	DisponibleCents     int64     `json:"disponible_cents"`
	SinComprobanteCents int64     `json:"sin_comprobante_cents"`
	TransitoCents       int64     `json:"transito_cents"`
	DiferenciaCents     int64     `json:"diferencia_cents"`
	PorReponerCents     int64     `json:"por_reponer_cents"`
	PorReembolsarCents  int64     `json:"por_reembolsar_cents"`
	Active              bool      `json:"active"`
	CreatedAt           time.Time `json:"created_at"`
}

func ValidFundingType(t string) bool {
	switch t {
	case "banco", "caja_chica", "tarjeta", "efectivo_empleado", "anticipo":
		return true
	}
	return false
}

func FundingTypeLabel(t string) string {
	switch t {
	case "banco":
		return "Banco"
	case "caja_chica":
		return "Caja chica"
	case "tarjeta":
		return "Tarjeta"
	case "efectivo_empleado":
		return "Efectivo empleado / reembolso"
	case "anticipo":
		return "Anticipo / préstamo interno"
	}
	return t
}

func centsText(c int64) string {
	sign := ""
	if c < 0 {
		sign = "-"
		c = -c
	}
	return fmt.Sprintf("%s$%d.%02d", sign, c/100, c%100)
}

// ComputeLiveBalances deriva saldo/disponible sin mezclar fuentes.
// Banco: inicial+entradas-cargos; el comprobante no resta otra vez.
// Tarjeta: saldo por pagar; disponible solo si hay límite capturado.
// Caja: fondo-comprobado-por comprobar. Efectivo: por reembolsar.
// Anticipo: entregado-comprobado-por comprobar.
func (f *FundingSource) ComputeLiveBalances() {
	if f.ComprobadoAprobadoCents == 0 && f.ComprobadoCents > 0 {
		f.ComprobadoAprobadoCents = f.ComprobadoCents
	}
	f.SinComprobanteCents = 0
	if (f.Type == "banco" || f.Type == "tarjeta") && f.CargosCents > f.MatchedCents {
		f.SinComprobanteCents = f.CargosCents - f.MatchedCents
	}
	f.TransitoCents = f.PorComprobarCents + f.SinCargoCents
	f.PorReponerCents, f.PorReembolsarCents = 0, 0
	switch f.Type {
	case "caja_chica":
		fondo := f.FixedFundCents
		if fondo == 0 {
			fondo = f.OpeningBalanceCents
		}
		f.BalanceCents = fondo - f.ComprobadoCents - f.PorComprobarCents
		f.DisponibleCents = f.BalanceCents
		f.PorReponerCents = f.ComprobadoAprobadoCents
		f.DiferenciaCents = 0
	case "efectivo_empleado":
		f.PorReembolsarCents = f.ComprobadoAprobadoCents
		f.BalanceCents = -f.PorReembolsarCents
		f.DisponibleCents = f.BalanceCents
		f.DiferenciaCents = f.BalanceCents
	case "anticipo":
		f.BalanceCents = f.OpeningBalanceCents - f.ComprobadoCents - f.PorComprobarCents
		f.DisponibleCents = f.BalanceCents
		if f.BalanceCents < 0 {
			f.PorReembolsarCents = -f.BalanceCents
			f.DiferenciaCents = f.BalanceCents
		} else {
			f.DiferenciaCents = 0
		}
	case "tarjeta":
		porPagar := f.OpeningBalanceCents + f.CargosCents - f.EntradasCents + f.SinCargoCents + f.PorComprobarCents
		f.BalanceCents = porPagar
		if f.CreditLimitCents > 0 {
			f.DisponibleCents = f.CreditLimitCents - porPagar
		} else {
			f.DisponibleCents = 0
		}
		f.DiferenciaCents = f.ComprobadoCents - f.CargosCents
	default:
		f.BalanceCents = f.OpeningBalanceCents + f.EntradasCents - f.CargosCents
		f.DisponibleCents = f.BalanceCents
		f.DiferenciaCents = f.ComprobadoCents - f.CargosCents
	}
}

// FundingIssue valida fondos. alreadyReserved es lo ya reservado por este
// mismo comprobante al editar/releer. Banco y efectivo no bloquean por
// fondos: banco exige movimiento/conciliación; efectivo crea por reembolsar.
func FundingIssue(f FundingSource, totalCents, alreadyReservedCents int64, responsibleName, currency string) string {
	if !f.Active {
		return fmt.Sprintf("El origen del dinero «%s» está inactivo: elige una fuente activa o actívala en Fuentes de fondos.", f.Name)
	}
	if currency != "" && f.Currency != "" && !strings.EqualFold(currency, f.Currency) {
		return fmt.Sprintf("La moneda del comprobante (%s) no coincide con la del origen «%s» (%s): no se convierte en silencio; corrige el origen o la moneda.", currency, f.Name, f.Currency)
	}
	if (f.Type == "anticipo" || f.Type == "efectivo_empleado") && strings.TrimSpace(f.ResponsibleName) != "" &&
		strings.TrimSpace(responsibleName) != "" &&
		!strings.EqualFold(strings.TrimSpace(f.ResponsibleName), strings.TrimSpace(responsibleName)) {
		return fmt.Sprintf("El origen «%s» es de %s, pero el comprobante dice responsable %s: corrige el responsable o elige el anticipo/reembolso de esa persona.", f.Name, f.ResponsibleName, responsibleName)
	}
	disponible := f.DisponibleCents + alreadyReservedCents
	switch f.Type {
	case "caja_chica":
		if totalCents > disponible {
			return fmt.Sprintf("Sin fondos suficientes en caja chica «%s»: disponible %s y el comprobante es %s; falta %s. Repone la caja, baja el vale por comprobar o cambia el origen del dinero.", f.Name, centsText(disponible), centsText(totalCents), centsText(totalCents-disponible))
		}
	case "anticipo":
		if totalCents > disponible {
			return fmt.Sprintf("Sin fondos suficientes en anticipo/préstamo interno «%s» de %s: saldo por comprobar %s y el comprobante es %s; falta %s. El excedente queda en revisión hasta autorizar reembolso, nuevo anticipo o cambiar el origen.", f.Name, f.ResponsibleName, centsText(disponible), centsText(totalCents), centsText(totalCents-disponible))
		}
	case "tarjeta":
		if f.CreditLimitCents > 0 && totalCents > disponible {
			return fmt.Sprintf("Sin fondos suficientes en tarjeta «%s»: crédito disponible %s y el comprobante es %s; falta %s. Paga la tarjeta, amplía el límite capturado o cambia el origen del dinero.", f.Name, centsText(disponible), centsText(totalCents), centsText(totalCents-disponible))
		}
	}
	return ""
}
