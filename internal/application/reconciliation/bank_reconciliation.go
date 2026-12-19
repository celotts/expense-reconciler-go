package reconciliation

import (
	"context"
	"fmt"
	"strings"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// BankReconciliation es la conciliación bancaria formal del lote/fuente:
// saldo inicial + abonos - cargos = saldo final calculado, contra el saldo
// del estado si se capturó, con partidas en tránsito explicadas.
type BankReconciliation struct {
	BatchID                  string                `json:"batch_id"`
	BatchFolio               string                `json:"batch_folio"`
	FundingSourceName        string                `json:"funding_source_name"`
	FundingType              string                `json:"funding_type"`
	OpeningBalanceCents      int64                 `json:"opening_balance_cents"`
	TotalCargosCents         int64                 `json:"total_cargos_cents"`
	TotalAbonosCents         int64                 `json:"total_abonos_cents"`
	CalculatedBalanceCents   int64                 `json:"calculated_balance_cents"`
	StatementBalanceCents    *int64                `json:"statement_balance_cents"`
	BalanceDifferenceCents   *int64                `json:"balance_difference_cents"`
	DocumentsTotalCents      int64                 `json:"documents_total_cents"`
	DocumentsExcludedCents   int64                 `json:"documents_excluded_cents"` // duplicado/rechazado/revisión/extemp. pendiente
	MatchedTotalCents        int64                 `json:"matched_total_cents"`
	DocumentsDifferenceCents int64                 `json:"documents_difference_cents"`
	TransitTransactions      []rec.BankTransaction `json:"transit_transactions"`
	TransitDocuments         []rec.Document        `json:"transit_documents"`
	Explanation              string                `json:"explanation"`
	// Caja chica
	FixedFundCents    int64                `json:"fixed_fund_cents"`
	ComprobadoCents   int64                `json:"comprobado_cents"`
	PorComprobarCents int64                `json:"por_comprobar_cents"`
	PorReponerCents   int64                `json:"por_reponer_cents"`
	PorResponsable    []ResponsibleBalance `json:"por_responsable"`
}

type ResponsibleBalance struct {
	ResponsibleName   string `json:"responsible_name"`
	ComprobadoCents   int64  `json:"comprobado_cents"`
	PorComprobarCents int64  `json:"por_comprobar_cents"`
	Count             int    `json:"count"`
}

// ComputeBankReconciliation es pura y probada: números que cuadran.
func ComputeBankReconciliation(b *rec.Batch, f *rec.FundingSource, docs []rec.Document, txns []rec.BankTransaction) *BankReconciliation {
	out := &BankReconciliation{
		BatchID: b.ID, BatchFolio: b.Folio, FundingSourceName: b.FundingSourceName,
		OpeningBalanceCents: b.OpeningBalanceCents, StatementBalanceCents: b.StatementBalanceCents,
		TransitTransactions: []rec.BankTransaction{}, TransitDocuments: []rec.Document{},
		PorResponsable: []ResponsibleBalance{},
	}
	if f != nil {
		out.FundingType = f.Type
		out.FixedFundCents = f.FixedFundCents
		if out.OpeningBalanceCents == 0 {
			out.OpeningBalanceCents = f.OpeningBalanceCents
		}
	}
	for _, t := range txns {
		if t.Status == "ignorado" {
			continue
		}
		if t.AmountCents < 0 {
			out.TotalCargosCents += -t.AmountCents
		} else {
			out.TotalAbonosCents += t.AmountCents
		}
		if t.Status == "sin_conciliar" {
			out.TransitTransactions = append(out.TransitTransactions, t)
		}
	}
	byResp := map[string]*ResponsibleBalance{}
	var respOrder []string
	for _, d := range docs {
		if !countsInTotal(d) {
			out.DocumentsExcludedCents += d.TotalCents
			if d.Status == "requiere_revision" || d.Status == "pendiente" {
				out.PorComprobarCents += d.TotalCents
				out.TransitDocuments = append(out.TransitDocuments, d)
			}
			continue
		}
		out.DocumentsTotalCents += d.TotalCents
		if d.Status == "conciliado" {
			out.MatchedTotalCents += d.TotalCents
			out.ComprobadoCents += d.TotalCents
		} else { // validado: comprobado, aún sin cargo
			out.ComprobadoCents += d.TotalCents
			out.TransitDocuments = append(out.TransitDocuments, d)
		}
		name := d.ResponsibleName
		if name == "" {
			name = "Sin responsable"
		}
		rb, ok := byResp[name]
		if !ok {
			rb = &ResponsibleBalance{ResponsibleName: name}
			byResp[name] = rb
			respOrder = append(respOrder, name)
		}
		rb.Count++
		rb.ComprobadoCents += d.TotalCents
	}
	for _, n := range respOrder {
		out.PorResponsable = append(out.PorResponsable, *byResp[n])
	}
	out.CalculatedBalanceCents = out.OpeningBalanceCents + out.TotalAbonosCents - out.TotalCargosCents
	if out.StatementBalanceCents != nil {
		diff := out.CalculatedBalanceCents - *out.StatementBalanceCents
		out.BalanceDifferenceCents = &diff
	}
	out.DocumentsDifferenceCents = out.DocumentsTotalCents - out.TotalCargosCents
	if out.FundingType == "caja_chica" {
		// Por reponer = comprobado: es lo que restaura el fondo fijo.
		// (fondo - comprobado es el efectivo esperado, no la reposición.)
		out.PorReponerCents = out.ComprobadoCents
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("Saldo inicial %s + abonos %s - cargos %s = saldo final calculado %s.",
		shared.Cents(out.OpeningBalanceCents), shared.Cents(out.TotalAbonosCents), shared.Cents(out.TotalCargosCents), shared.Cents(out.CalculatedBalanceCents)))
	if out.StatementBalanceCents != nil {
		if *out.BalanceDifferenceCents == 0 {
			parts = append(parts, "Cuadra con el saldo del estado de cuenta.")
		} else {
			parts = append(parts, fmt.Sprintf("Difiere del saldo del estado (%s) por %s: revisa partidas en tránsito o movimientos faltantes/duplicados.",
				shared.Cents(*out.StatementBalanceCents), shared.Cents(*out.BalanceDifferenceCents)))
		}
	} else {
		parts = append(parts, "Captura el saldo final del estado de cuenta en el lote para comparar contra el calculado.")
	}
	parts = append(parts, fmt.Sprintf("Partidas en tránsito: %d movimiento(s) sin conciliar y %d comprobante(s) sin cargo. Diferencia comprobantes vs cargos: %s.",
		len(out.TransitTransactions), len(out.TransitDocuments), shared.Cents(out.DocumentsDifferenceCents)))
	if out.FundingType == "caja_chica" {
		parts = append(parts, fmt.Sprintf("Caja chica: fondo fijo %s - comprobado %s - por comprobar %s = efectivo esperado %s; por reponer (comprobado) %s.",
			shared.Cents(out.FixedFundCents), shared.Cents(out.ComprobadoCents), shared.Cents(out.PorComprobarCents), shared.Cents(out.FixedFundCents-out.ComprobadoCents-out.PorComprobarCents), shared.Cents(out.PorReponerCents)))
	}
	out.Explanation = strings.Join(parts, " ")
	return out
}

func (s BatchService) BankReconciliation(ctx context.Context, a Actor, batchID string) (*BankReconciliation, error) {
	b, err := s.Repo.GetBatch(ctx, a.TenantID, batchID)
	if err != nil {
		return nil, err
	}

	f, _ := s.Repo.GetFunding(ctx, a.TenantID, b.FundingSourceID)
	docs, err := s.Repo.ListDocuments(ctx, a.TenantID, batchID, "", "")
	if err != nil {
		return nil, err
	}

	txns, err := s.Repo.ListTransactions(ctx, a.TenantID, batchID, "")
	if err != nil {
		return nil, err
	}
	return ComputeBankReconciliation(b, f, docs, txns), nil
}

// countsInTotal: definición única de comprobante que suma en totales.
// Espejo SQL en reconciliation_repo.go (batchSelect, Dashboard, fundingCols),
// period_repo.go y board_repo.go: deben cambiar juntos.
func countsInTotal(d rec.Document) bool {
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
