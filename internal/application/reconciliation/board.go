package reconciliation

import (
	"context"
	"fmt"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// Tablero banco / caja chica del periodo. Solo lectura.
// Definición de "comprobante que cuenta": rec.Document.CountsInTotal
// (validado/conciliado, no rechazado, extemporáneo solo aprobado y nunca
// CFDI cancelado; el cancelado se ve en excluidos, no suma).
// El tenant sale del JWT (Actor), nunca de un parámetro.

type BoardRow struct {
	FundingID, FundingName, FundingType, Bank, Last4 string
	ResponsibleName                                  string
	FixedFundCents, CreditLimitCents                 int64
	SourceOpeningCents                               int64
	BatchID, Folio, BatchStatus                      string // BatchID "" = fuente sin lote en el periodo
	OpeningBalanceCents                              int64
	StatementBalanceCents                            *int64
	CargosCents, AbonosCents                         int64
	MatchedCents                                     int64 // comprobantes que cuentan y ya tienen cargo
	DocumentsTotalCents                              int64 // comprobantes que cuentan
	DocumentsExcludedCents                           int64
	DocumentsExcludedCount                           int
	SinCargoCents                                    int64 // validado que cuenta, aún sin cargo
	ComprobadoAprobadoCents                          int64
	ValesPorComprobarCents                           int64 // en revisión/pendiente, no rechazado
	CargosSinComprobanteCount                        int
	TransitDocCount                                  int
}

type BoardRepo interface {
	BoardRows(ctx context.Context, tenantID string, year, month int) ([]BoardRow, error)
}

type BatchBoard struct {
	BatchID                  string `json:"batch_id"`
	Folio                    string `json:"folio"`
	Status                   string `json:"status"`
	OpeningBalanceCents      int64  `json:"opening_balance_cents"` // saldo inicial
	CargosCents              int64  `json:"cargos_cents"`          // cargos del estado
	AbonosCents              int64  `json:"abonos_cents"`
	MatchedCents             int64  `json:"matched_cents"`         // conciliado (comprobante con cargo)
	SinComprobanteCents      int64  `json:"sin_comprobante_cents"` // cargos − conciliado
	SinComprobanteCount      int    `json:"sin_comprobante_count"`
	DocumentsTotalCents      int64  `json:"documents_total_cents"`    // comprobantes que cuentan
	DocumentsExcludedCents   int64  `json:"documents_excluded_cents"` // duplicado/cancelado/rechazado/revisión/extemp. pendiente
	DocumentsExcludedCount   int    `json:"documents_excluded_count"`
	SinCargoCents            int64  `json:"sin_cargo_cents"` // comprobante sin cargo (tránsito)
	TransitDocCount          int    `json:"transit_doc_count"`
	DocumentsDifferenceCents int64  `json:"documents_difference_cents"` // comprobantes − cargos
	CalculatedBalanceCents   int64  `json:"calculated_balance_cents"`   // inicial + abonos − cargos
	StatementBalanceCents    *int64 `json:"statement_balance_cents"`    // saldo final del estado, si se capturó
	BalanceDifferenceCents   *int64 `json:"balance_difference_cents"`   // calculado − estado
	CuadraConEstado          *bool  `json:"cuadra_con_estado"`
}

type CashBoard struct {
	FixedFundCents           int64  `json:"fixed_fund_cents"` // fondo fijo
	ComprobadoCents          int64  `json:"comprobado_cents"` // comprobantes que cuentan
	ComprobadoAprobadoCents  int64  `json:"comprobado_aprobado_cents"`
	ValesPorComprobarCents   int64  `json:"vales_por_comprobar_cents"`   // proxy: en revisión/pendiente (no hay tabla de vales)
	EffectiveExpectedCents   int64  `json:"efectivo_esperado_cents"`     // fondo − comprobado − vales
	PorReponerCents          int64  `json:"por_reponer_cents"`           // comprobado aprobado: restaura el fondo
	PorReponerPendienteCents int64  `json:"por_reponer_pendiente_cents"` // comprobado aún sin aprobar
	ArqueoCents              *int64 `json:"arqueo_cents"`                // conteo físico capturado, si se manda
	ArqueoDifferenceCents    *int64 `json:"arqueo_difference_cents"`     // arqueo − efectivo esperado
}

type SourceBoard struct {
	FundingID           string       `json:"funding_id"`
	Name                string       `json:"name"`
	Type                string       `json:"type"`
	Bank                string       `json:"bank,omitempty"`
	Last4               string       `json:"last4,omitempty"`
	ResponsibleName     string       `json:"responsible_name,omitempty"`
	OpeningBalanceCents int64        `json:"opening_balance_cents"`
	EntradasCents       int64        `json:"entradas_cents"`
	CargosCents         int64        `json:"cargos_cents"`
	ComprobadoCents     int64        `json:"comprobado_cents"`
	SinComprobanteCents int64        `json:"sin_comprobante_cents"`
	PorComprobarCents   int64        `json:"por_comprobar_cents"`
	TransitoCents       int64        `json:"transito_cents"`
	BalanceCents        int64        `json:"balance_cents"`
	DisponibleCents     int64        `json:"disponible_cents"`
	DiferenciaCents     int64        `json:"diferencia_cents"`
	PorReponerCents     int64        `json:"por_reponer_cents"`
	PorReembolsarCents  int64        `json:"por_reembolsar_cents"`
	CreditLimitCents    int64        `json:"credit_limit_cents"`
	FixedFundCents      int64        `json:"fixed_fund_cents"`
	Batches             []BatchBoard `json:"batches"`
	Cash                *CashBoard   `json:"cash,omitempty"`
	Explanation         string       `json:"explanation"`
}

type Board struct {
	Year    int           `json:"year"`
	Month   int           `json:"month"`
	Sources []SourceBoard `json:"sources"`
}

type BoardService struct{ Repo BoardRepo }

// Board arma el tablero del periodo. arqueoCents (conteo físico de caja)
// es opcional; si hay más de una caja chica, fundingID dice cuál.
func (s BoardService) Board(ctx context.Context, a Actor, year, month int, arqueoCents *int64, fundingID string) (*Board, error) {
	if month < 1 || month > 12 || year < 2000 || year > 2100 {
		return nil, shared.Validation("el periodo del tablero no es válido (año y mes)")
	}
	if arqueoCents != nil && *arqueoCents < 0 {
		return nil, shared.Validation("el arqueo no puede ser negativo")
	}
	rows, err := s.Repo.BoardRows(ctx, a.TenantID, year, month)
	if err != nil {
		return nil, err
	}
	return ComputeBoard(year, month, rows, arqueoCents, fundingID)
}

// ComputeBoard es pura y probada: agrupa por fuente y deriva los campos.
func ComputeBoard(year, month int, rows []BoardRow, arqueoCents *int64, fundingID string) (*Board, error) {
	out := &Board{Year: year, Month: month, Sources: []SourceBoard{}}
	idx := map[string]int{}
	cashRows := map[string]*BoardRow{} // acumulador por fuente
	seenSource := map[string]bool{}
	for _, r := range rows {
		i, ok := idx[r.FundingID]
		if !ok {
			out.Sources = append(out.Sources, SourceBoard{
				FundingID: r.FundingID, Name: r.FundingName, Type: r.FundingType,
				Bank: r.Bank, Last4: r.Last4, ResponsibleName: r.ResponsibleName,
				CreditLimitCents: r.CreditLimitCents, FixedFundCents: r.FixedFundCents,
				Batches: []BatchBoard{},
			})
			i = len(out.Sources) - 1
			idx[r.FundingID] = i
			acc := r
			acc.CargosCents, acc.AbonosCents, acc.MatchedCents = 0, 0, 0
			acc.DocumentsTotalCents, acc.ComprobadoAprobadoCents, acc.ValesPorComprobarCents = 0, 0, 0
			acc.SinCargoCents, acc.DocumentsExcludedCents, acc.DocumentsExcludedCount = 0, 0, 0
			acc.OpeningBalanceCents = 0
			cashRows[r.FundingID] = &acc
		}
		acc := cashRows[r.FundingID]
		firstRow := !seenSource[r.FundingID]
		seenSource[r.FundingID] = true
		acc.CargosCents += r.CargosCents
		acc.AbonosCents += r.AbonosCents
		if firstRow {
			acc.DocumentsTotalCents += r.DocumentsTotalCents
			acc.ComprobadoAprobadoCents += r.ComprobadoAprobadoCents
			acc.ValesPorComprobarCents += r.ValesPorComprobarCents
			acc.MatchedCents += r.MatchedCents
			acc.SinCargoCents += r.SinCargoCents
			acc.DocumentsExcludedCents += r.DocumentsExcludedCents
			acc.DocumentsExcludedCount += r.DocumentsExcludedCount
			acc.OpeningBalanceCents = r.OpeningBalanceCents
			if acc.OpeningBalanceCents == 0 {
				acc.OpeningBalanceCents = r.SourceOpeningCents
			}
		}
		if r.BatchID == "" {
			continue // fuente sin lote en el periodo: se muestra en ceros
		}
		bb := BatchBoard{
			BatchID: r.BatchID, Folio: r.Folio, Status: r.BatchStatus,
			OpeningBalanceCents: r.OpeningBalanceCents,
			CargosCents:         r.CargosCents, AbonosCents: r.AbonosCents,
			MatchedCents:           r.MatchedCents,
			SinComprobanteCents:    r.CargosCents - r.MatchedCents,
			SinComprobanteCount:    r.CargosSinComprobanteCount,
			DocumentsTotalCents:    r.DocumentsTotalCents,
			DocumentsExcludedCents: r.DocumentsExcludedCents,
			DocumentsExcludedCount: r.DocumentsExcludedCount,
			SinCargoCents:          r.SinCargoCents, TransitDocCount: r.TransitDocCount,
			DocumentsDifferenceCents: r.DocumentsTotalCents - r.CargosCents,
			CalculatedBalanceCents:   r.OpeningBalanceCents + r.AbonosCents - r.CargosCents,
			StatementBalanceCents:    r.StatementBalanceCents,
		}
		if r.StatementBalanceCents != nil {
			diff := bb.CalculatedBalanceCents - *r.StatementBalanceCents
			bb.BalanceDifferenceCents = &diff
			cuadra := diff == 0
			bb.CuadraConEstado = &cuadra
		}
		out.Sources[i].Batches = append(out.Sources[i].Batches, bb)
	}

	cajas := 0
	for i := range out.Sources {
		src := &out.Sources[i]
		if src.Type == "caja_chica" {
			cajas++
			acc := cashRows[src.FundingID]
			cash := &CashBoard{
				FixedFundCents:           acc.FixedFundCents,
				ComprobadoCents:          acc.DocumentsTotalCents,
				ComprobadoAprobadoCents:  acc.ComprobadoAprobadoCents,
				ValesPorComprobarCents:   acc.ValesPorComprobarCents,
				PorReponerCents:          acc.ComprobadoAprobadoCents,
				PorReponerPendienteCents: acc.DocumentsTotalCents - acc.ComprobadoAprobadoCents,
			}
			cash.EffectiveExpectedCents = cash.FixedFundCents - cash.ComprobadoCents - cash.ValesPorComprobarCents
			src.Cash = cash
		}
		acc := cashRows[src.FundingID]
		live := rec.FundingSource{
			Type: src.Type, OpeningBalanceCents: acc.OpeningBalanceCents,
			FixedFundCents: acc.FixedFundCents, CreditLimitCents: acc.CreditLimitCents,
			EntradasCents: acc.AbonosCents, CargosCents: acc.CargosCents,
			MatchedCents: acc.MatchedCents, SinCargoCents: acc.SinCargoCents,
			ComprobadoCents:         acc.DocumentsTotalCents,
			ComprobadoAprobadoCents: acc.ComprobadoAprobadoCents,
			PorComprobarCents:       acc.ValesPorComprobarCents, Active: true,
		}
		live.ComputeLiveBalances()
		src.OpeningBalanceCents = acc.OpeningBalanceCents
		src.EntradasCents, src.CargosCents = live.EntradasCents, live.CargosCents
		src.ComprobadoCents, src.SinComprobanteCents = live.ComprobadoCents, live.SinComprobanteCents
		src.PorComprobarCents, src.TransitoCents = live.PorComprobarCents, live.TransitoCents
		src.BalanceCents, src.DisponibleCents, src.DiferenciaCents = live.BalanceCents, live.DisponibleCents, live.DiferenciaCents
		src.PorReponerCents, src.PorReembolsarCents = live.PorReponerCents, live.PorReembolsarCents
		src.Explanation = explainSource(*src)
	}
	if arqueoCents != nil {
		target := -1
		for i := range out.Sources {
			if out.Sources[i].Type != "caja_chica" {
				continue
			}
			if fundingID == "" || out.Sources[i].FundingID == fundingID {
				if target >= 0 {
					return nil, shared.Validation("hay más de una caja chica: indica funding_id para el arqueo")
				}
				target = i
			}
		}
		if target < 0 {
			return nil, shared.Validation("no se encontró la caja chica para el arqueo")
		}
		cash := out.Sources[target].Cash
		cash.ArqueoCents = arqueoCents
		diff := *arqueoCents - cash.EffectiveExpectedCents
		cash.ArqueoDifferenceCents = &diff
		out.Sources[target].Explanation = explainSource(out.Sources[target])
	}
	_ = cajas
	return out, nil
}

func explainSource(s SourceBoard) string {
	if s.Type == "caja_chica" && s.Cash != nil {
		c := s.Cash
		msg := fmt.Sprintf("Fondo %s − comprobado %s − vales por comprobar %s = efectivo esperado %s. Por reponer (comprobado aprobado): %s.",
			shared.Cents(c.FixedFundCents), shared.Cents(c.ComprobadoCents),
			shared.Cents(c.ValesPorComprobarCents), shared.Cents(c.EffectiveExpectedCents),
			shared.Cents(c.PorReponerCents))
		if c.ArqueoDifferenceCents != nil {
			if *c.ArqueoDifferenceCents == 0 {
				msg += " El arqueo cuadra con el efectivo esperado."
			} else {
				msg += fmt.Sprintf(" El arqueo difiere del efectivo esperado por %s: revisa vales y comprobantes en revisión.",
					shared.Cents(*c.ArqueoDifferenceCents))
			}
		}
		return msg
	}
	switch s.Type {
	case "efectivo_empleado":
		return fmt.Sprintf("Efectivo de %s: comprobado aprobado %s queda por reembolsar; no baja del banco hasta que se le pague. En revisión/por comprobar: %s.", s.ResponsibleName, shared.Cents(s.PorReembolsarCents), shared.Cents(s.PorComprobarCents))
	case "anticipo":
		return fmt.Sprintf("Anticipo/préstamo interno de %s: entregado %s − comprobado %s − por comprobar %s = saldo por comprobar %s.", s.ResponsibleName, shared.Cents(s.OpeningBalanceCents), shared.Cents(s.ComprobadoCents), shared.Cents(s.PorComprobarCents), shared.Cents(s.DisponibleCents))
	case "tarjeta":
		if s.CreditLimitCents > 0 {
			return fmt.Sprintf("Tarjeta: por pagar %s de un límite de %s; crédito disponible %s. Cargos sin comprobante %s; comprobantes en tránsito %s.", shared.Cents(s.BalanceCents), shared.Cents(s.CreditLimitCents), shared.Cents(s.DisponibleCents), shared.Cents(s.SinComprobanteCents), shared.Cents(s.TransitoCents))
		}
		return fmt.Sprintf("Tarjeta sin límite capturado: por pagar %s; cargos sin comprobante %s. Captura el límite en Fuentes para validar crédito disponible.", shared.Cents(s.BalanceCents), shared.Cents(s.SinComprobanteCents))
	}
	if len(s.Batches) == 0 {
		return "Sin lote en este periodo: crea el lote y sube el estado de cuenta para ver el tablero."
	}
	b := s.Batches[0]
	msg := fmt.Sprintf("Saldo inicial %s + abonos %s − cargos %s = saldo final calculado %s. Conciliado %s; cargos sin comprobante %s (%d); comprobantes sin cargo %s.",
		shared.Cents(b.OpeningBalanceCents), shared.Cents(b.AbonosCents), shared.Cents(b.CargosCents),
		shared.Cents(b.CalculatedBalanceCents), shared.Cents(b.MatchedCents),
		shared.Cents(b.SinComprobanteCents), b.SinComprobanteCount, shared.Cents(b.SinCargoCents))
	if b.CuadraConEstado != nil {
		if *b.CuadraConEstado {
			msg += " Cuadra con el saldo del estado de cuenta."
		} else {
			msg += fmt.Sprintf(" Difiere del saldo del estado por %s.", shared.Cents(*b.BalanceDifferenceCents))
		}
	} else {
		msg += " Captura el saldo final del estado en el lote para comparar."
	}
	if b.DocumentsExcludedCount > 0 {
		msg += fmt.Sprintf(" No cuentan %d comprobante(s) por %s (duplicado, CFDI cancelado, rechazado, en revisión o extemporáneo pendiente).",
			b.DocumentsExcludedCount, shared.Cents(b.DocumentsExcludedCents))
	}
	return msg
}
